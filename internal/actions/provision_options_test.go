package actions

import (
	"errors"
	"testing"
)

// optionOpts returns a valid request with one change applied.
func optionOpts(change func(*CreateVMOpts)) CreateVMOpts {
	opts := fullCreateOpts()
	change(&opts)
	return opts
}

func TestSubmitCreateVMRejectsBadOptions(t *testing.T) {
	cases := []struct {
		name   string
		change func(*CreateVMOpts)
	}{
		{"negative cores", func(o *CreateVMOpts) { o.Cores = -1 }},
		{"minimum memory above memory", func(o *CreateVMOpts) { o.MinMemoryMiB = 4096 }},
		{"minimum memory under the floor", func(o *CreateVMOpts) { o.MinMemoryMiB = 10 }},
		{"shutdown timeout too low", func(o *CreateVMOpts) { o.ShutdownTimeout = 1 }},
		{"shutdown timeout too high", func(o *CreateVMOpts) { o.ShutdownTimeout = 900 }},
		{"cpuset with letters", func(o *CreateVMOpts) { o.CPUSet = "abc" }},
		{"uuid with the wrong shape", func(o *CreateVMOpts) { o.UUID = "not-a-uuid" }},
		{"machine type with a space", func(o *CreateVMOpts) { o.MachineType = "q 35" }},
		{"secure boot on the CSM bootloader", func(o *CreateVMOpts) { o.SecureBoot = true; o.Bootloader = "UEFI_CSM" }},
		{"disk I/O type unknown", func(o *CreateVMOpts) { o.Disk.IOType = "FAST" }},
		{"disk sector size unknown", func(o *CreateVMOpts) { o.Disk.LogicalSector = 1024 }},
		{"physical sector without a logical one", func(o *CreateVMOpts) { o.Disk.PhysicalSector = 4096 }},
		{"nic type unknown", func(o *CreateVMOpts) { o.NIC.Type = "RTL8139" }},
		{"nic mac with the wrong shape", func(o *CreateVMOpts) { o.NIC.MAC = "12:34" }},
		{"display resolution unknown", func(o *CreateVMOpts) { o.Display.Resolution = "100x100" }},
		{"display bind is not an address", func(o *CreateVMOpts) { o.Display.Bind = "everywhere" }},
		{"web port with the web console off", func(o *CreateVMOpts) {
			off := false
			o.Display.Web = &off
			o.Display.WebPort = 5950
		}},
	}
	for _, tc := range cases {
		s := newProvisionStore(&fakeProvisioner{})
		if _, err := s.SubmitCreateVM(optionOpts(tc.change)); !errors.Is(err, ErrBadCreate) {
			t.Errorf("%s: err = %v, want ErrBadCreate", tc.name, err)
		}
	}
}

func TestSubmitCreateVMAcceptsGoodOptions(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)
	opts := optionOpts(func(o *CreateVMOpts) {
		o.Cores, o.Threads, o.CPUSet, o.NodeSet = 2, 2, "0-3,8", "0-1"
		o.MinMemoryMiB, o.ShutdownTimeout = 1024, 120
		o.SecureBoot, o.TPM, o.HyperV = true, true, true
		o.MachineType, o.UUID = "q35", "123e4567-e89b-12d3-a456-426614174000"
		o.Disk.IOType, o.Disk.LogicalSector, o.Disk.PhysicalSector = "NATIVE", 512, 4096
		o.NIC.Type, o.NIC.MAC = "E1000", "00:a0:98:12:34:56"
		o.Display.Resolution, o.Display.Bind = "1920x1080", "127.0.0.1"
	})
	job, err := s.SubmitCreateVM(opts)
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)

	got := fp.creates[0]
	if got.Cores != 2 || got.Threads != 2 || got.CPUSet != "0-3,8" || got.MinMemoryMiB != 1024 ||
		!got.SecureBoot || !got.TPM || got.MachineType != "q35" || got.ShutdownTimeout != 120 {
		t.Errorf("create params = %+v, want every option carried through", got)
	}
}

// TestCreateOptionDefaults checks the defaults of the fields that the
// form leaves empty. The NIC is virtio, and the console listens on every
// interface. The console default is the most important. The middleware
// default of 127.0.0.1 would hide the console from the LAN.
func TestCreateOptionDefaults(t *testing.T) {
	opts := fullCreateOpts()
	if err := normalizeCreate(&opts); err != nil {
		t.Fatalf("normalizeCreate: %v", err)
	}
	if opts.NIC.Type != "VIRTIO" {
		t.Errorf("nic type = %q, want VIRTIO", opts.NIC.Type)
	}
	if opts.Display.Bind != "0.0.0.0" {
		t.Errorf("display bind = %q, want 0.0.0.0", opts.Display.Bind)
	}
	if opts.Display.Web != nil {
		t.Error("display web was set by normalize; an absent value must keep the web console on")
	}
}
