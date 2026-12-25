package web

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"pademelon/internal/actions"
	"pademelon/internal/model"
)

// fakeVMs records the device-add request and answers with a job. The
// other VMSubmitter methods are not used here.
type fakeVMs struct {
	added   actions.DeviceAddOpts
	deleted actions.VMDeleteOpts
	err     error
}

func (f *fakeVMs) SubmitCreateVM(actions.CreateVMOpts) (*actions.Job, error) { return nil, nil }
func (f *fakeVMs) SubmitCloneVM(int, string, map[string]string) (*actions.Job, error) {
	return nil, nil
}
func (f *fakeVMs) SubmitVMUpdate(actions.UpdateVMOpts) (*actions.Job, error) { return nil, nil }
func (f *fakeVMs) SubmitDeviceUpdate(context.Context, actions.DeviceUpdateOpts) (*actions.Job, error) {
	return nil, nil
}
func (f *fakeVMs) SubmitDeviceDelete(context.Context, actions.DeviceDeleteOpts) (*actions.Job, error) {
	return nil, nil
}
func (f *fakeVMs) SubmitVMDelete(_ context.Context, opts actions.VMDeleteOpts) (*actions.Job, error) {
	f.deleted = opts
	if f.err != nil {
		return nil, f.err
	}
	return &actions.Job{ID: "del1", Domain: opts.Domain, Action: actions.ActionVMDelete}, nil
}
func (f *fakeVMs) SubmitDeviceAdd(_ context.Context, opts actions.DeviceAddOpts) (*actions.Job, error) {
	f.added = opts
	if f.err != nil {
		return nil, f.err
	}
	return &actions.Job{ID: "add1", Domain: opts.Domain, Action: actions.ActionDeviceAdd}, nil
}

// TestDeviceAddRoute checks the route. The VM id comes from the cache, and
// the body reaches the store. The token guards the route. A refusal from
// the store gives a 400.
func TestDeviceAddRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{VMs: []model.VM{{Domain: "4_alpine", ID: 4}, {Domain: "manual"}}})
	fake := &fakeVMs{}
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1", VMs: fake})
	cookie := loginCookie(t, s, "tok-1")

	rec := postJSON(s, "/api/vm/4_alpine/device-add", cookie, `{"nic":{"attach":"br0"},"vmId":99}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("add = %d %s, want 202", rec.Code, rec.Body.String())
	}
	if fake.added.VMID != 4 || fake.added.Domain != "4_alpine" {
		t.Errorf("store got vm %d %q, want 4 from the cache, not the body's 99", fake.added.VMID, fake.added.Domain)
	}
	if fake.added.NIC == nil || fake.added.NIC.Attach != "br0" {
		t.Errorf("store got nic %+v, want br0", fake.added.NIC)
	}

	if rec := postJSON(s, "/api/vm/4_alpine/device-add", "", `{"nic":{"attach":"br0"}}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("no cookie = %d, want 401", rec.Code)
	}
	if rec := postJSON(s, "/api/vm/manual/device-add", cookie, `{"nic":{"attach":"br0"}}`); rec.Code != http.StatusNotFound {
		t.Errorf("VM without a middleware id = %d, want 404", rec.Code)
	}
	fake.err = fmt.Errorf("%w: give exactly one device", actions.ErrBadUpdate)
	if rec := postJSON(s, "/api/vm/4_alpine/device-add", cookie, `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("refused add = %d, want 400", rec.Code)
	}
}

// TestVMDeleteRoute checks the VM delete route. The VM id comes from the
// cache. The typed name and the zvols choice reach the store. The login
// guards the route. A VM that is not stopped gives a 409.
func TestVMDeleteRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{VMs: []model.VM{{Domain: "7_testvm", ID: 7}}})
	fake := &fakeVMs{}
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1", VMs: fake})
	cookie := loginCookie(t, s, "tok-1")

	rec := postJSON(s, "/api/vm/7_testvm/vm-delete", cookie, `{"confirm":"7_testvm","zvols":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("delete = %d %s, want 202", rec.Code, rec.Body.String())
	}
	if fake.deleted.VMID != 7 || fake.deleted.Confirm != "7_testvm" || !fake.deleted.Zvols {
		t.Errorf("store got %+v, want vm 7, the typed name and zvols", fake.deleted)
	}
	if rec := postJSON(s, "/api/vm/7_testvm/vm-delete", "", `{"confirm":"7_testvm"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("no cookie = %d, want 401", rec.Code)
	}
	fake.err = fmt.Errorf("%w: 7_testvm is running", actions.ErrInvalidState)
	if rec := postJSON(s, "/api/vm/7_testvm/vm-delete", cookie, `{"confirm":"7_testvm"}`); rec.Code != http.StatusConflict {
		t.Errorf("running VM = %d, want 409", rec.Code)
	}
}

type fakeZvols struct {
	moved     actions.MoveOpts
	destroyed string
	err       error
}

func (f *fakeZvols) SubmitZvolMove(_ context.Context, o actions.MoveOpts) (*actions.Job, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.moved = o
	return &actions.Job{ID: "m1"}, nil
}
func (f *fakeZvols) SubmitZvolDestroy(_ context.Context, domain, ds string) (*actions.Job, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.destroyed = ds
	return &actions.Job{ID: "d1"}, nil
}

// TestZvolRoutes checks the move and destroy routes: the VM id comes
// from the cache, the login gates them, and a running VM is a 409.
func TestZvolRoutes(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{VMs: []model.VM{{Domain: "4_alpine", ID: 4}}})
	fake := &fakeZvols{}
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1", Zvols: fake})
	cookie := loginCookie(t, s, "tok-1")

	rec := postJSON(s, "/api/vm/4_alpine/zvol-move", cookie, `{"device":57,"target":"nvme/vms","name":"a-disk1","vmId":99}`)
	if rec.Code != http.StatusAccepted || fake.moved.VMID != 4 || fake.moved.Device != 57 || fake.moved.Target != "nvme/vms" {
		t.Errorf("move = %d %s, store got %+v", rec.Code, rec.Body.String(), fake.moved)
	}
	if rec := postJSON(s, "/api/vm/4_alpine/zvol-destroy", cookie, `{"dataset":"tank/vms/old"}`); rec.Code != http.StatusAccepted || fake.destroyed != "tank/vms/old" {
		t.Errorf("destroy = %d, store got %q", rec.Code, fake.destroyed)
	}
	if rec := postJSON(s, "/api/vm/4_alpine/zvol-move", "", `{}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("move without login = %d, want 401", rec.Code)
	}
	fake.err = fmt.Errorf("%w: 4_alpine is running", actions.ErrInvalidState)
	if rec := postJSON(s, "/api/vm/4_alpine/zvol-move", cookie, `{"device":57}`); rec.Code != http.StatusConflict {
		t.Errorf("running VM = %d, want 409", rec.Code)
	}
}
