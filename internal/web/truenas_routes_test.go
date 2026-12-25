package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pademelon/internal/model"
	"pademelon/internal/snapshots"
	"pademelon/internal/truenas"
)

// fakeTruenas is the whole TruenasStatusProvider interface, with set answers.
type fakeTruenas struct {
	st truenas.Status
}

func (f *fakeTruenas) Status() truenas.Status { return f.st }

func newTruenasTestServer(provider TruenasStatusProvider) *Server {
	return New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Truenas: provider})
}

func TestTruenasStatusRoute(t *testing.T) {
	// On and connected: version and connected flag flow through.
	up := newTruenasTestServer(&fakeTruenas{st: truenas.Status{
		Connected: true, Version: "TrueNAS-25.10.5", Since: time.Unix(1788746207, 0),
		Host: "nas.local",
	}})
	code, _, body := doGetBody(up, "/api/truenas", nil)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	for _, want := range []string{`"connected": true`, `"version": "TrueNAS-25.10.5"`, `"host": "nas.local"`} {
		if !strings.Contains(body, want) {
			t.Errorf("status body missing %s, got: %s", want, body)
		}
	}

	// On and down: connected false, the error shows, and the version can stay.
	down := newTruenasTestServer(&fakeTruenas{st: truenas.Status{
		Connected: false, Version: "TrueNAS-25.10.5", Error: "dial refused",
	}})
	_, _, body = doGetBody(down, "/api/truenas", nil)
	if !strings.Contains(body, `"connected": false`) || !strings.Contains(body, "dial refused") {
		t.Errorf("down status body = %s, want connected false and the error", body)
	}
	if !strings.Contains(body, "TrueNAS-25.10.5") {
		t.Errorf("down status should keep the last known version, got: %s", body)
	}
}

func TestVMSnapshotsRoute(t *testing.T) {
	// The list comes from the snapshot service; the route only glues it
	// to HTTP. An unknown name gets the same 404 as the XML route.
	cache := model.NewCache()
	cache.Set(model.Snapshot{
		Polled: time.Unix(1788746207, 0),
		VMs:    []model.VM{{Domain: "14_alpine_test"}},
	})
	snaps := &fakeSnaps{out: snapshots.State{
		Domain: "14_alpine_test",
		Status: truenas.Status{Connected: true, Version: "TrueNAS-25.10.5"},
		Snapshots: []model.ZfsSnapshot{
			{ID: "nvme/vms/x@pademelon-x-2026-09-07_13-08", Name: "pademelon-x-2026-09-07_13-08", Created: 1788749817},
		},
	}}
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Snaps: snaps})

	code, _, body := doGetBody(s, "/api/vm/14_alpine_test/snapshots", nil)
	if code != http.StatusOK {
		t.Fatalf("snapshots route = %d, want 200", code)
	}
	for _, want := range []string{`"id": "nvme/vms/x@pademelon-x-2026-09-07_13-08"`, `"connected": true`} {
		if !strings.Contains(body, want) {
			t.Errorf("snapshots body missing %s, got: %s", want, body)
		}
	}
	if snaps.requests != 1 || snaps.force {
		t.Errorf("service should see one non-forced request, got %d (force %v)", snaps.requests, snaps.force)
	}

	// A force request reaches the service as one.
	code, _, _ = doGetBody(s, "/api/vm/14_alpine_test/snapshots?force=1", nil)
	if code != http.StatusOK || !snaps.force || snaps.requests != 2 {
		t.Errorf("force request = %d, saw %d requests (last force %v)", code, snaps.requests, snaps.force)
	}

	code, _, _ = doGetBody(s, "/api/vm/99_ghost/snapshots", nil)
	if code != http.StatusNotFound {
		t.Errorf("unknown domain = %d, want 404 (and the service must not see it)", code)
	}
	if snaps.requests != 2 {
		t.Errorf("unknown domain reached the service %d times, want 0 more", snaps.requests-2)
	}

	// Integration off: the route still answers, with truenas null and an
	// empty list. That is a clear "off", not a 404.
	off := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme})
	code, _, body = doGetBody(off, "/api/vm/14_alpine_test/snapshots", nil)
	if code != http.StatusOK || !strings.Contains(body, `"truenas": null`) {
		t.Errorf("integration-off snapshots = %d %s, want 200 with truenas null", code, body)
	}
}

func TestRefreshSnapshotsRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{VMs: []model.VM{{Domain: "14_alpine_test"}}})
	snaps := &fakeSnaps{}
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Snaps: snaps})

	rec := httptest.NewRequest("POST", "/api/refresh-snapshots", nil)
	outer := httptest.NewRecorder()
	s.Handler().ServeHTTP(outer, rec)
	if outer.Code != http.StatusOK || !strings.Contains(outer.Body.String(), "requested 3") {
		t.Errorf("refresh-snapshots = %d %s, want 200 counting the sweep", outer.Code, outer.Body.String())
	}
	if snaps.sweeps != 1 {
		t.Errorf("RefreshAll called %d times, want 1", snaps.sweeps)
	}

	// Integration off: 503, the same honesty as the snapshot verb.
	off := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme})
	outer = httptest.NewRecorder()
	off.Handler().ServeHTTP(outer, rec)
	if outer.Code != http.StatusServiceUnavailable {
		t.Errorf("refresh-snapshots with integration off = %d, want 503", outer.Code)
	}
}

// fakeSnaps is the SnapshotProvider interface, with set answers.
type fakeSnaps struct {
	out      snapshots.State
	domain   string
	force    bool
	requests int
	sweeps   int
}

func (f *fakeSnaps) Request(domain string, force bool) snapshots.State {
	f.requests++
	f.domain, f.force = domain, force
	return f.out
}

func (f *fakeSnaps) RefreshAll() int {
	f.sweeps++
	return 3
}

// fakeWizard is the WizardInventory interface, with set answers.
type fakeWizard struct {
	vms     []truenas.VMRow
	bridges []string
	isos    []string
	disks   []truenas.DiskImage
	err     error
}

func (f *fakeWizard) VMs(context.Context) ([]truenas.VMRow, error) { return f.vms, f.err }

func (f *fakeWizard) NicAttachChoices(context.Context) ([]string, error) { return f.bridges, f.err }

func (f *fakeWizard) ISOs(ctx context.Context, dataset string) ([]string, error) {
	if dataset == "" {
		return nil, f.err
	}
	return f.isos, f.err
}

func (f *fakeWizard) DiskImages(ctx context.Context, dataset string) ([]truenas.DiskImage, error) {
	return f.disks, f.err
}

func (f *fakeWizard) VirtualSize(ctx context.Context, dataset, name string) (int64, error) {
	return 20 << 30, f.err
}

func TestWizardRoute(t *testing.T) {
	// Off: the route answers 503 like every other middleware read.
	off := New(Config{Token: testToken, Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})
	code, _, body := doGetBody(off, "/api/wizard", bearer())
	if code != http.StatusServiceUnavailable {
		t.Errorf("wizard with integration off = %d %s, want 503", code, body)
	}

	// On: the three lists flow through, and a missing image location
	// answers an empty ISO list rather than an error.
	on := New(Config{Token: testToken, Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme,
		Wizard: &fakeWizard{
			vms:     []truenas.VMRow{{ID: 7, Name: "alpine_test", Status: "RUNNING"}},
			bridges: []string{"br0"},
			isos:    []string{"install.iso"},
			disks:   []truenas.DiskImage{{Name: "haos.qcow2", Size: 400 << 20}},
		}})
	code, _, body = doGetBody(on, "/api/wizard", bearer())
	if code != http.StatusOK {
		t.Fatalf("wizard without an image location = %d, want 200", code)
	}
	for _, want := range []string{`"name": "alpine_test"`, `"bridges"`, `"isos": []`} {
		if !strings.Contains(body, want) {
			t.Errorf("wizard body missing %s, got: %s", want, body)
		}
	}

	code, _, body = doGetBody(on, "/api/wizard?image=tank/isos", bearer())
	if code != http.StatusOK || !strings.Contains(body, `"install.iso"`) || !strings.Contains(body, `"haos.qcow2"`) {
		t.Errorf("wizard with an image location = %d %s, want the ISO and the disk image listed", code, body)
	}

	// The video card choice needs TrueNAS 27.
	for version, want := range map[string]string{"25.10.5": `"videoModels": []`, "27.0.1": `"VIRTIO"`} {
		s := New(Config{Token: testToken, Truenas: &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: true, Version: version}},
			Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Wizard: &fakeWizard{}})
		if _, _, body := doGetBody(s, "/api/wizard", bearer()); !strings.Contains(body, want) {
			t.Errorf("wizard on %s = %s, want %s", version, body, want)
		}
	}

	// The disk size of an image, for the size field of a new disk.
	code, _, body = doGetBody(on, "/api/image/virtual-size?dataset=tank/isos&name=haos.qcow2", bearer())
	if code != http.StatusOK || !strings.Contains(body, `"size": 21474836480`) {
		t.Errorf("virtual size = %d %s, want 20 GiB", code, body)
	}

	// On but the middleware refused: the reason is the answer.
	refused := New(Config{Token: testToken, Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme,
		Wizard: &fakeWizard{err: errors.New("[Errno 13] call not permitted")}})
	code, _, body = doGetBody(refused, "/api/wizard?image=tank/isos", bearer())
	if code != http.StatusBadGateway {
		t.Errorf("refused wizard = %d, want 502", code)
	}
	if !strings.Contains(body, "call not permitted") {
		t.Errorf("refused wizard body = %s, want the middleware's reason", body)
	}
}

// fakeDatasets is the DatasetLister interface, with set answers.
type fakeDatasets struct {
	out []string
	err error
}

func (f *fakeDatasets) Datasets(context.Context) ([]string, error) {
	return f.out, f.err
}

func TestDatasetsRoute(t *testing.T) {
	// Off: the route answers 503 with a reason, as the snapshot sweep
	// does. The settings dialog shows the reason, not a list.
	off := New(Config{Token: testToken, Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})
	code, _, body := doGetBody(off, "/api/datasets", bearer())
	if code != http.StatusServiceUnavailable {
		t.Errorf("datasets with integration off = %d %s, want 503", code, body)
	}

	// On: the names flow through as the dialog's two pickers expect.
	on := New(Config{Token: testToken, Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme,
		Datasets: &fakeDatasets{out: []string{"nvme", "nvme/vms"}}})
	code, _, body = doGetBody(on, "/api/datasets", bearer())
	if code != http.StatusOK {
		t.Fatalf("datasets = %d, want 200", code)
	}
	for _, want := range []string{`"nvme"`, `"nvme/vms"`} {
		if !strings.Contains(body, want) {
			t.Errorf("datasets body missing %s, got: %s", want, body)
		}
	}

	// On but the middleware refused the call: the reason is the answer.
	refused := New(Config{Token: testToken, Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme,
		Datasets: &fakeDatasets{err: errors.New("[Errno 13] call not permitted")}})
	code, _, body = doGetBody(refused, "/api/datasets", bearer())
	if code != http.StatusBadGateway {
		t.Errorf("refused datasets = %d, want 502", code)
	}
	if !strings.Contains(body, "call not permitted") {
		t.Errorf("refused datasets body = %s, want the middleware's reason", body)
	}
}

// fakeVMConfig is the VMConfigSource interface, with set answers.
type fakeVMConfig struct {
	inst    truenas.VMInstance
	devices []truenas.VMDevice
	err     error
}

func (f *fakeVMConfig) VMGet(ctx context.Context, id int) (truenas.VMInstance, error) {
	return f.inst, f.err
}

func (f *fakeVMConfig) VMDevices(ctx context.Context, id int) ([]truenas.VMDevice, error) {
	return f.devices, f.err
}

func TestVMConfigRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{VMs: []model.VM{
		{Domain: "7_alpine_test", ID: 7},
		{Domain: "weird-name"}, // no TrueNAS id in the name
	}})
	wiz := &fakeWizard{bridges: []string{"br0"}, isos: []string{"a.iso"}}
	cfg := &fakeVMConfig{
		inst:    truenas.VMInstance{ID: 7, Name: "alpine_test", MemoryMiB: 512, VCPUs: 1, Bootloader: "UEFI", CPUMode: "HOST-PASSTHROUGH", Time: "LOCAL"},
		devices: []truenas.VMDevice{{ID: 3, Order: 100, Dtype: "CDROM", Attributes: map[string]any{"path": "/mnt/tank/isos/a.iso"}}},
	}
	on := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		Wizard: wiz, VMConfig: cfg, Token: testToken})

	code, _, body := doGetBody(on, "/api/vm/7_alpine_test/config?image=tank/isos", bearer())
	if code != http.StatusOK {
		t.Fatalf("config = %d, want 200", code)
	}
	for _, want := range []string{`"cpuMode": "HOST-PASSTHROUGH"`, `"videoModel": ""`, `"dtype": "CDROM"`, `"bridges"`, `"a.iso"`} {
		if !strings.Contains(body, want) {
			t.Errorf("config body missing %s, got: %s", want, body)
		}
	}

	// A domain with no middleware id: a clear refusal, not a guess.
	code, _, body = doGetBody(on, "/api/vm/weird-name/config", bearer())
	if code != http.StatusNotFound {
		t.Errorf("config for a non-TrueNAS domain = %d %s, want 404", code, body)
	}

	code, _, _ = doGetBody(on, "/api/vm/99_ghost/config", bearer())
	if code != http.StatusNotFound {
		t.Errorf("config for an unknown domain = %d, want 404", code)
	}

	// No config source: 503, the same as every middleware read.
	off := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: testToken})
	if code, _, _ = doGetBody(off, "/api/vm/7_alpine_test/config", bearer()); code != http.StatusServiceUnavailable {
		t.Errorf("config without a source = %d, want 503", code)
	}

	// The route needs the login, because the device attributes carry
	// the display password.
	tok := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		Wizard: wiz, VMConfig: cfg, Token: "tok-1"})
	if code, _, _ = doGetBody(tok, "/api/vm/7_alpine_test/config", nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous config = %d, want 401", code)
	}
}

// fakeUploader records one streamed ISO.
type fakeUploader struct {
	dataset string
	name    string
	body    string
	err     error
}

func (f *fakeUploader) UploadImage(ctx context.Context, dataset, name string, size int64, body io.Reader) error {
	f.dataset, f.name = dataset, name
	b, err := io.ReadAll(body)
	f.body = string(b)
	if err != nil {
		// The real uploader fails when the body fails, for example on a
		// hash mismatch at the end of the stream.
		return err
	}
	return f.err
}

// TestISORouteChecksSHA256 checks the optional hash field: a match gives
// 200, a mismatch gives 422 and names the file, and a bad value is
// refused before the file streams.
func TestISORouteChecksSHA256(t *testing.T) {
	// The SHA-256 of "iso-bytes".
	sum := sha256.Sum256([]byte("iso-bytes"))
	good := hex.EncodeToString(sum[:])
	upload := func(hash string) (*httptest.ResponseRecorder, *fakeUploader) {
		body := "--BOUND\r\n" +
			"Content-Disposition: form-data; name=\"dataset\"\r\n\r\ntank/isos\r\n" +
			"--BOUND\r\n" +
			"Content-Disposition: form-data; name=\"sha256\"\r\n\r\n" + hash + "\r\n" +
			"--BOUND\r\n" +
			"Content-Disposition: form-data; name=\"file\"; filename=\"install.iso\"\r\n\r\n" +
			"iso-bytes\r\n" +
			"--BOUND--\r\n"
		up := &fakeUploader{}
		s := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, ISOs: up, Token: testToken})
		req := httptest.NewRequest("POST", "/api/iso/upload", strings.NewReader(body))
		req.Header = bearer()
		req.Header.Set("Content-Type", `multipart/form-data; boundary="BOUND"`)
		req.Header.Set("X-Requested-With", "pademelon")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec, up
	}
	if rec, _ := upload(strings.ToUpper(good)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "matches") {
		t.Errorf("matching hash = %d %s", rec.Code, rec.Body.String())
	}
	if rec, _ := upload(strings.Repeat("0", 64)); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "install.iso") {
		t.Errorf("wrong hash = %d %s, want 422 that names the file", rec.Code, rec.Body.String())
	}
	if rec, up := upload("abc"); rec.Code != http.StatusBadRequest || up.name != "" {
		t.Errorf("bad hash = %d, uploader got %q; want 400 before the upload", rec.Code, up.name)
	}
}

func TestISORouteStreamsThrough(t *testing.T) {
	const body = "--BOUND\r\n" +
		"Content-Disposition: form-data; name=\"dataset\"\r\n\r\n" +
		"tank/isos\r\n" +
		"--BOUND\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"install.iso\"\r\n" +
		"Content-Type: application/octet-stream\r\n\r\n" +
		"iso-bytes\r\n" +
		"--BOUND--\r\n"

	up := &fakeUploader{}
	s := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, ISOs: up, Token: testToken})
	req := httptest.NewRequest("POST", "/api/iso/upload", strings.NewReader(body))
	req.Header = bearer()
	req.Header.Set("Content-Type", `multipart/form-data; boundary="BOUND"`)
	req.Header.Set("X-Requested-With", "pademelon")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload route = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if up.dataset != "tank/isos" || up.name != "install.iso" || up.body != "iso-bytes" {
		t.Errorf("streamed = %q %q %q, want the dataset, name and bytes", up.dataset, up.name, up.body)
	}

	// No dataset in the body: refused before any bytes move.
	up2 := &fakeUploader{}
	s2 := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, ISOs: up2, Token: testToken})
	noDs := strings.Replace(body, "tank/isos", "", 1)
	req2 := httptest.NewRequest("POST", "/api/iso/upload", strings.NewReader(noDs))
	req2.Header = bearer()
	req2.Header.Set("Content-Type", `multipart/form-data; boundary="BOUND"`)
	req2.Header.Set("X-Requested-With", "pademelon")
	rec2 := httptest.NewRecorder()
	s2.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Errorf("upload without a dataset = %d, want 400", rec2.Code)
	}

	// Anonymous is refused.
	tok := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, ISOs: &fakeUploader{}, Token: "tok-1"})
	req3 := httptest.NewRequest("POST", "/api/iso/upload", strings.NewReader(body))
	req3.Header.Set("Content-Type", `multipart/form-data; boundary="BOUND"`)
	req3.Header.Set("X-Requested-With", "pademelon")
	rec3 := httptest.NewRecorder()
	tok.Handler().ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Errorf("anonymous upload with token on = %d, want 401", rec3.Code)
	}
}
