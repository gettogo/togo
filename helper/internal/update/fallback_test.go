package update_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/update"
	"github.com/gettogo/togo/helper/internal/update/updatetest"
)

// twoHosts points update at first, with second as its fallback.
func twoHosts(t *testing.T, first, second *updatetest.Server) update.Source {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(first.Certificate())
	pool.AddCert(second.Certificate())
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	t.Cleanup(transport.CloseIdleConnections)
	src := first.Source()
	src.FallbackURL = second.URL + "/releases"
	src.Client = &http.Client{Transport: transport}
	return src
}

func installedIs(t *testing.T, exe string, want []byte) {
	t.Helper()
	data, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(data, want) {
		t.Errorf("binary = %q, %v; want %q", data, err, want)
	}
}

func TestUpdateDownloadsFromTheFirstHostWhenItAnswers(t *testing.T) {
	const v = "v1.0.1"
	first := updatetest.NewServer(t)
	first.Publish(t, v, newBinary)
	second := first.Mirror(t)
	src := twoHosts(t, first, second)

	latest, newer, err := update.Check(context.Background(), src, "v1.0.0")
	if err != nil || latest != v || !newer {
		t.Fatalf("Check = %q, %v, %v; want %s, true", latest, newer, err, v)
	}
	asked := second.Requests()
	exe := installed(t)
	if err := update.Apply(context.Background(), src, v, exe); err != nil {
		t.Fatal(err)
	}
	installedIs(t, exe, newBinary)
	if n := second.Requests() - asked; n != 0 {
		t.Errorf("the fallback host got %d download requests, want none", n)
	}
}

// A host that is behind must not hide a release the other host has, in
// either order.
func TestCheckTakesTheNewestLatestOfBothHosts(t *testing.T) {
	ahead := updatetest.NewServer(t)
	ahead.Publish(t, "v1.0.1", newBinary)
	ahead.Publish(t, "v1.0.2", newBinary)
	behind := ahead.Mirror(t)
	behind.SetLatest("v1.0.1")
	for name, src := range map[string]update.Source{
		"first host behind":  twoHosts(t, behind, ahead),
		"second host behind": twoHosts(t, ahead, behind),
	} {
		latest, newer, err := update.Check(context.Background(), src, "v1.0.1")
		if err != nil || latest != "v1.0.2" || !newer {
			t.Errorf("%s: Check = %q, %v, %v; want v1.0.2, true", name, latest, newer, err)
		}
	}
}

func TestCheckFailsOnlyWhenNoHostAnswers(t *testing.T) {
	first := updatetest.NewServer(t)
	second := first.Mirror(t)
	src := twoHosts(t, first, second)
	if _, _, err := update.Check(context.Background(), src, "v1.0.0"); err == nil {
		t.Error("Check succeeded with no release on either host")
	}
}

func TestUpdateFallsBackWhenTheFirstHostHasNoReleases(t *testing.T) {
	const v = "v1.0.1"
	second := updatetest.NewServer(t)
	second.Publish(t, v, newBinary)
	first := second.Mirror(t)
	first.Remove(v)
	src := twoHosts(t, first, second)

	latest, newer, err := update.Check(context.Background(), src, "v1.0.0")
	if err != nil || latest != v || !newer {
		t.Fatalf("Check = %q, %v, %v; want %s, true", latest, newer, err, v)
	}
	exe := installed(t)
	if err := update.Apply(context.Background(), src, v, exe); err != nil {
		t.Fatal(err)
	}
	installedIs(t, exe, newBinary)
}

func TestUpdateFallsBackWhenTheFirstHostIsUnreachable(t *testing.T) {
	const v = "v1.0.1"
	second := updatetest.NewServer(t)
	second.Publish(t, v, newBinary)
	first := second.Mirror(t)
	src := twoHosts(t, first, second)
	first.Close()

	if latest, _, err := update.Check(context.Background(), src, "v1.0.0"); err != nil || latest != v {
		t.Fatalf("Check = %q, %v; want %s", latest, err, v)
	}
	exe := installed(t)
	if err := update.Apply(context.Background(), src, v, exe); err != nil {
		t.Fatal(err)
	}
	installedIs(t, exe, newBinary)
}

// A first host that serves a correctly signed checksum list with another
// archive must not get its archive installed, and must not stop the update:
// every file then comes from the fallback.
func TestUpdateFallsBackWhenTheFirstHostFailsVerification(t *testing.T) {
	const v = "v1.0.1"
	second := updatetest.NewServer(t)
	second.Publish(t, v, newBinary)
	first := second.Mirror(t)
	first.Put(v, archiveName(v), updatetest.Archive(t, []byte("evil")))
	src := twoHosts(t, first, second)

	exe := installed(t)
	if err := update.Apply(context.Background(), src, v, exe); err != nil {
		t.Fatal(err)
	}
	installedIs(t, exe, newBinary)
}

func TestUpdateRefusesWhenBothHostsFailVerification(t *testing.T) {
	const v = "v1.0.1"
	first := updatetest.NewServer(t)
	first.Publish(t, v, newBinary)
	first.Put(v, archiveName(v), updatetest.Archive(t, []byte("evil")))
	second := first.Mirror(t)
	src := twoHosts(t, first, second)

	exe := installed(t)
	err := update.Apply(context.Background(), src, v, exe)
	if !errors.Is(err, update.ErrChecksum) {
		t.Fatalf("Apply = %v, want ErrChecksum", err)
	}
	untouched(t, exe)
	if first.Requests() == 0 || second.Requests() == 0 {
		t.Errorf("requests: first %d, second %d; want both asked", first.Requests(), second.Requests())
	}
}

func TestUpdateRefusesPlainHTTPFallback(t *testing.T) {
	const v = "v1.0.1"
	second := updatetest.NewServer(t)
	second.Publish(t, v, newBinary)
	first := second.Mirror(t)
	first.Remove(v)
	src := twoHosts(t, first, second)
	src.FallbackURL = "http://" + second.Listener.Addr().String() + "/releases"

	exe := installed(t)
	if err := update.Apply(context.Background(), src, v, exe); !errors.Is(err, update.ErrNotHTTPS) {
		t.Errorf("Apply = %v, want ErrNotHTTPS", err)
	}
	untouched(t, exe)
}

func TestUpdateDoesNotRetryACancelledRequest(t *testing.T) {
	const v = "v1.0.1"
	first := updatetest.NewServer(t)
	first.Publish(t, v, newBinary)
	second := first.Mirror(t)
	src := twoHosts(t, first, second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, _, err := update.Check(ctx, src, "v1.0.0"); !errors.Is(err, context.Canceled) {
		t.Errorf("Check = %v, want context.Canceled", err)
	}
	if n := second.Requests(); n != 0 {
		t.Errorf("the fallback host got %d requests, want none", n)
	}
}
