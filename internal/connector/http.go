package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/poorants/saerok/internal/mcpserver"
	"github.com/poorants/saerok/internal/store"
)

// From is where Claude's connectors call from, as Anthropic publishes it:
// https://platform.claude.com/docs/en/api/ip-addresses
var From = []netip.Prefix{netip.MustParsePrefix("160.79.104.0/21"), netip.MustParsePrefix("153.61.216.0/21")}

const (
	resourceMeta = "/.well-known/oauth-protected-resource/mcp"
	serverMeta   = "/.well-known/oauth-authorization-server"
)

// Handler is all that the internet can reach. The person's browser needs
// /authorize, which only sends it on to the tailnet. The two descriptions say
// nothing but addresses. The rest answers Claude's servers only.
func Handler(s *State, c Settings, documents *store.Store, door *store.Door, version string, w *Watch) http.Handler {
	mux := http.NewServeMux()
	resource := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource: c.URL, AuthorizationServers: []string{c.Origin()}, ResourceName: "Saerok", BearerMethodsSupported: []string{"header"}})
	mux.Handle(resourceMeta, resource)
	mux.Handle(strings.TrimSuffix(resourceMeta, "/mcp"), resource)
	mux.HandleFunc("GET "+serverMeta, func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]any{
			"issuer": c.Origin(), "authorization_endpoint": c.Origin() + "/authorize", "token_endpoint": c.Origin() + "/token",
			"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
			"client_id_metadata_document_supported": true, "authorization_response_iss_parameter_supported": true})
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		if c.Home == "" {
			http.Error(w, "saerok serve has not said yet where it is", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, c.Home+"/outside/allow?"+r.URL.Query().Encode(), http.StatusFound)
	})
	mux.Handle("POST /token", claudeOnly(http.MaxBytesHandler(token(s, c, w), 1<<16)))
	mux.Handle("/mcp", claudeOnly(auth.RequireBearerToken(func(ctx context.Context, t string, _ *http.Request) (*auth.TokenInfo, error) {
		who, until, err := s.Who(ctx, t)
		if err != nil {
			log.Print("connector: refused a token: ", err)
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{Expiration: until, UserID: who}, nil
	}, &auth.RequireBearerTokenOptions{ResourceMetadataURL: c.Origin() + resourceMeta})(tools(s, documents, door, version, w))))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func tools(s *State, documents *store.Store, door *store.Door, version string, w *Watch) http.Handler {
	return http.MaxBytesHandler(mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		who := auth.TokenInfoFromContext(r.Context()).UserID
		return mcpserver.Outside(documents, door, who+" (Claude app)", version, func(tool, what string, bytes int) error {
			if err := w.use(who, bytes); err != nil {
				tool, bytes = tool+" (refused)", 0
				return errors.Join(err, s.noteUse(context.WithoutCancel(r.Context()), who, tool, what, bytes))
			}
			return s.noteUse(context.WithoutCancel(r.Context()), who, tool, what, bytes)
		})
		// Behind a proxy the public name in a request to this device is right,
		// and no request gets here without a token.
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true}), 1<<20)
}

func token(s *State, c Settings, watch *Watch) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			refuse(w, "invalid_request", "the form cannot be read")
			return
		}
		f := r.PostForm
		for _, v := range f {
			if len(v) > 1 {
				refuse(w, "invalid_request", "a field is there twice")
				return
			}
		}
		if f.Get("client_id") != Client {
			refuse(w, "invalid_client", "only Claude can connect")
			return
		}
		if f.Has("resource") && f.Get("resource") != c.URL {
			refuse(w, "invalid_target", "this is "+c.URL)
			return
		}
		if now, _, err := s.Settings(r.Context()); err != nil || !now.On {
			refuse(w, "invalid_grant", "the connector is off")
			return
		}
		var t Tokens
		var err error
		switch f.Get("grant_type") {
		case "authorization_code":
			if f.Get("redirect_uri") != Callback {
				refuse(w, "invalid_grant", "another redirect_uri")
				return
			}
			t, err = s.Redeem(r.Context(), f.Get("code"), f.Get("code_verifier"))
		case "refresh_token":
			t, err = s.Renew(r.Context(), f.Get("refresh_token"))
		default:
			refuse(w, "unsupported_grant_type", "")
			return
		}
		if errors.Is(err, ErrGrant) {
			log.Printf("connector: refused a %s", f.Get("grant_type"))
			watch.Alert("grant", "a wrong, old or used "+f.Get("grant_type")+" was refused. Once in a while this is Claude itself after a long pause")
			refuse(w, "invalid_grant", "")
			return
		} else if err != nil {
			log.Print("connector: ", err)
			answer(w, http.StatusInternalServerError, map[string]any{"error": "server_error"})
			return
		}
		answer(w, 200, map[string]any{"access_token": t.Access, "token_type": "Bearer", "expires_in": int(accessLife.Seconds()), "refresh_token": t.Refresh})
	})
}

func refuse(w http.ResponseWriter, code, why string) {
	m := map[string]any{"error": code}
	if why != "" {
		m["error_description"] = why
	}
	answer(w, http.StatusBadRequest, m)
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// claudeOnly turns away what does not come from Anthropic's addresses. Others
// use those too, so this comes on top of the token. The address is the last one
// in X-Forwarded-For, which the proxy or tunnel on this device put there.
func claudeOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		all := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		a, err := netip.ParseAddr(strings.TrimSpace(all[len(all)-1]))
		if err != nil || !slices.ContainsFunc(From, func(p netip.Prefix) bool { return p.Contains(a.Unmap()) }) {
			log.Printf("connector: refused a request from %q, which is not Claude", fmt.Sprint(a))
			http.Error(w, "this address answers Claude only", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
