package datadack_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func TestApps(t *testing.T) {
	s, c, ctx := connect(t)
	github := must[*datadack.GitHubConnection](t)(c.Apps.Connection(ctx, "Shop-Dev"))
	if gone := must[*datadack.GitHubConnection](t)(c.Apps.Connection(ctx, "left")); github == nil || gone != nil {
		t.Fatalf("got %+v and the revoked %+v", github, gone)
	}
	app := must[*datadack.App](t)(c.Apps.Create(ctx, datadack.AppCreate{InstallationID: github.InstallationID, RepoOwner: datadacktest.GitHubLogin, RepoName: "web", Framework: "nextjs", Env: map[string]string{"A": "b"}}))
	if app.Name != "web" || app.Branch != "main" || app.URL == "" || app.SetupURL == "" {
		t.Errorf("got %+v", app)
	}
	if v := must[*datadack.App](t)(c.Apps.Update(ctx, app.ID, datadack.AppUpdate{Branch: "live", AppBuild: datadack.AppBuild{NodeVersion: "24", BuildCommand: "make"}})); v.Name != "web" || v.Branch != "live" || v.NodeVersion != "24" {
		t.Errorf("got %+v", v)
	}
	if v := must[*datadack.App](t)(c.Apps.Update(ctx, app.ID, datadack.AppUpdate{})); v.BuildCommand != "" || v.Branch != "live" {
		t.Errorf("got %+v", v)
	}
	if v := must[*datadack.App](t)(c.Apps.SetSubdomain(ctx, app.ID, "shop")); v.Subdomain != "shop" || v.URL == app.URL {
		t.Errorf("got %+v", v)
	}
	if err := c.Apps.SetEnv(ctx, app.ID, map[string]string{"X": "1", "Y": "2"}); err != nil {
		t.Error(err)
	}
	if names := must[[]string](t)(c.Apps.EnvNames(ctx, app.ID)); len(names) != 2 || names[0] != "X" {
		t.Errorf("got %v", names)
	}
	if rows := must[[]datadack.App](t)(c.Apps.List(ctx)); len(rows) != 1 {
		t.Errorf("listed %d", len(rows))
	}

	host := must[*datadack.AppHostname](t)(c.Apps.AddHostname(ctx, app.ID, "www.example.com"))
	if host.DNS.Target == "" || host.Status != datadack.StatusPending || host.AppID != app.ID {
		t.Errorf("got %+v", host)
	}
	s.Change("apphostname", host.Hostname, datadacktest.Object{"left": 2})
	if v := must[*datadack.AppHostname](t)(c.Apps.WaitHostname(ctx, host.Hostname)); v.Status != datadack.StatusActive {
		t.Errorf("got %+v", v)
	}

	files := certificate(t, "www.example.com")
	cert := must[*datadack.Certificate](t)(c.Domains.ImportCertificate(ctx, files))
	if again := must[*datadack.Certificate](t)(c.Domains.ImportCertificate(ctx, files)); again.ID != cert.ID || cert.Names[0] != "www.example.com" {
		t.Errorf("got %+v, then %+v", cert, again)
	}
	if rows := must[[]datadack.Certificate](t)(c.Domains.Certificates(ctx)); len(rows) != 1 {
		t.Errorf("listed %d", len(rows))
	}
	if _, err := c.Domains.ImportCertificate(ctx, certificate(t, "other.example.org")); err == nil {
		t.Error("a certificate of somebody else's hostname was taken")
	}

	// It stays readable after it was given up.
	s.Change("apphostname", host.Hostname, datadacktest.Object{"status": "released"})
	if _, err := c.Apps.GetHostname(ctx, host.Hostname); !datadack.IsNotFound(err) {
		t.Errorf("got %v", err)
	}
	for range 2 {
		for _, err := range []error{c.Domains.DeleteCertificate(ctx, cert.ID), c.Apps.RemoveHostname(ctx, host.Hostname), c.Apps.Delete(ctx, app.ID)} {
			if err != nil {
				t.Error(err)
			}
		}
	}
	if _, err := c.Apps.Get(ctx, app.ID); !datadack.IsNotFound(err) {
		t.Errorf("got %v", err)
	}
	if _, err := c.Apps.GetHostname(ctx, host.Hostname); !datadack.IsNotFound(err) {
		t.Errorf("got %v", err)
	}
}

func TestHostnameThatIsNeverFound(t *testing.T) {
	s, c, ctx := connect(t)
	s.Put("apphostname", datadacktest.Object{"id": "www.example.com", "hostname": "www.example.com", "status": "pending", "left": 1 << 30})
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if v, err := c.Apps.WaitHostname(ctx, "www.example.com"); err == nil || v == nil || v.Status != datadack.StatusPending {
		t.Errorf("got %+v, %v", v, err)
	}
}

func certificate(t *testing.T, name string) datadack.CertificateFiles {
	t.Helper()
	key := must[*ecdsa.PrivateKey](t)(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	form := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	raw := must[[]byte](t)(x509.CreateCertificate(rand.Reader, form, form, &key.PublicKey, key))
	secret := must[[]byte](t)(x509.MarshalPKCS8PrivateKey(key))
	return datadack.CertificateFiles{Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})), PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}))}
}
