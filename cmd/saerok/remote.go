package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// serverAddress completes what a person entered: the name of the device is
// enough. Empty or "local" means there is no server, and this computer keeps the
// documents. The bundle for Claude's app asks for one of the two, so that nobody
// shares nothing without knowing it.
func serverAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	// An app that knows no value for a setting may pass its placeholder on.
	if s == "" || strings.EqualFold(s, "local") || strings.HasPrefix(s, "${") {
		return "", nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%q is not the address of a Saerok server; it looks like http://home.tail1234.ts.net:%d/mcp", s, defaultPort)
	}
	if u.Port() == "" && u.Scheme == "http" {
		u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(defaultPort))
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/mcp"
	}
	return u.String(), nil
}

// remote is "saerok mcp" for an app that can only start a program: it hands
// every message on to a server of saerok serve, and opens no database here.
func remote(ctx context.Context, address string, in io.Reader, out io.Writer) error {
	client := &http.Client{Timeout: time.Minute}
	var (
		wait    sync.WaitGroup
		mu      sync.Mutex // guards out
		version string     // agreed on in initialize; set before anything else is sent
	)
	defer wait.Wait()
	send := func(line []byte, m message, version string) []byte {
		body, err := post(ctx, client, address, line, m, version)
		if m.ID == nil {
			return nil
		}
		if err != nil {
			body, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{
				"code": -32000, "message": "The Saerok server at " + address + " could not be used: " + err.Error()}})
		}
		mu.Lock()
		defer mu.Unlock()
		out.Write(append(body, '\n'))
		return body
	}
	lines := make(chan []byte)
	ended := make(chan error, 1)
	go func() {
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				ended <- err
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-ended:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case line := <-lines:
			var m message
			if err := json.Unmarshal(line, &m); err != nil {
				continue
			}
			if m.Method == "initialize" {
				var r struct {
					Result struct {
						ProtocolVersion string `json:"protocolVersion"`
					} `json:"result"`
				}
				json.Unmarshal(send(line, m, ""), &r)
				version = r.Result.ProtocolVersion
				continue
			}
			v := version
			wait.Go(func() { send(line, m, v) })
		}
	}
}

// message is what has to be known of a message to pass it on over HTTP.
type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
		Meta struct {
			Version string `json:"io.modelcontextprotocol/protocolVersion"`
		} `json:"_meta"`
	} `json:"params"`
}

func post(ctx context.Context, client *http.Client, address string, line []byte, m message, version string) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(line))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	// Later versions of the protocol want these beside the message.
	if m.Params.Meta.Version != "" {
		version = m.Params.Meta.Version
	}
	for k, v := range map[string]string{"Mcp-Protocol-Version": version, "Mcp-Method": m.Method, "Mcp-Name": m.Params.Name + m.Params.URI} {
		if v != "" {
			r.Header.Set(k, v)
		}
	}
	res, err := client.Do(r)
	if err != nil {
		var e *url.Error
		if errors.As(err, &e) {
			err = e.Err // without the address, which the caller names
		}
		return nil, fmt.Errorf("%w. Is it running, and is Tailscale connected on this device?", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	// An error of the protocol itself comes with a status too, but as JSON.
	if body = bytes.TrimSpace(body); json.Valid(body) && len(body) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		return body, nil
	}
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %.300s", res.Status, body)
	}
	if m.ID != nil {
		return nil, errors.New("something else than Saerok answers there")
	}
	return nil, nil
}
