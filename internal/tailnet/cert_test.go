package tailnet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestCertificate(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	who := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"home.tail1.ts.net"}, NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, who, who, &key.PublicKey, key)
	secret, _ := x509.MarshalECPrivateKey(key)
	both := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: secret})...)
	n := &Node{Name: "home.tail1.ts.net", command: func(_ context.Context, args ...string) ([]byte, error) {
		if got := strings.Join(args, " "); got != "cert --cert-file=- --key-file=- home.tail1.ts.net" {
			t.Error(got)
		}
		return both, nil
	}}
	get, err := n.Certificate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{GetCertificate: get})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	roots := x509.NewCertPool()
	cert, _ := x509.ParseCertificate(der)
	roots.AddCert(cert)
	c, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "home.tail1.ts.net"})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	n.command = func(context.Context, ...string) ([]byte, error) { return nil, errors.New("access denied") }
	if _, err := n.Certificate(context.Background()); err == nil || !strings.Contains(err.Error(), "--operator") {
		t.Error("no hint:", err)
	}
}
