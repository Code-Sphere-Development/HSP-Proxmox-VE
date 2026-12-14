package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func fixtureResources(t *testing.T) []resource {
	t.Helper()
	var env struct {
		Data []resource `json:"data"`
	}
	if err := json.Unmarshal([]byte(resourcesJSON), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func deviceByID(m model, id string) (pluginsdk.Device, bool) {
	for _, d := range m.devices {
		if d.ExternalID == id {
			return d, true
		}
	}
	return pluginsdk.Device{}, false
}

func TestBuildModelDevices(t *testing.T) {
	m := buildModel("abc", "de", fixtureResources(t), nil)
	var ids []string
	for _, d := range m.devices {
		ids = append(ids, d.ExternalID+"="+d.Name)
	}
	want := []string{
		"pve-abc-lxc-200=db (200)", "pve-abc-n-pve1=pve1", "pve-abc-n-pve2=pve2", "pve-abc-qemu-100=web (100)",
		"pve-abc-s-local-pve1=local (pve1)", "pve-abc-s-nas=nas",
	}
	if strings.Join(ids, "|") != strings.Join(want, "|") {
		t.Errorf("devices:\n got %v\nwant %v", ids, want)
	}
	if m.nodes != 2 || m.guests != 2 || m.stores != 2 {
		t.Errorf("counts %d/%d/%d", m.nodes, m.guests, m.stores)
	}
}

func state(m model, id string) report { return m.states[id] }

func TestBuildModelNode(t *testing.T) {
	m := buildModel("abc", "de", fixtureResources(t), nil)
	n := "pve-abc-n-pve1/"
	if r := state(m, n+"online"); r.avail != pluginsdk.Available || r.value["on"] != true {
		t.Errorf("online %+v", r)
	}
	checks := map[string]float64{"cpu": 5.2, "memory": 25, "memory_used": 4, "memory_total": 16, "disk": 10, "uptime": 86400}
	for k, want := range checks {
		r := state(m, n+k)
		if r.avail != pluginsdk.Available || r.value["value"] != want {
			t.Errorf("%s = %+v, want %v", k, r, want)
		}
	}
	// The offline node: online=false, the figures are unavailable.
	o := "pve-abc-n-pve2/"
	if r := state(m, o+"online"); r.avail != pluginsdk.Available || r.value["on"] != false {
		t.Errorf("offline node online %+v", r)
	}
	if r := state(m, o+"cpu"); r.avail != pluginsdk.Unavailable || r.reason == "" || r.value != nil {
		t.Errorf("offline node cpu %+v", r)
	}
	d, _ := deviceByID(m, "pve-abc-n-pve1")
	if c := capOf(d, "online"); c.Type != pluginsdk.TypeBinarySensor || c.DisplayHint != "connectivity" {
		t.Errorf("online cap %+v", c)
	}
	if c := capOf(d, "cpu"); c.Attributes["unit"] != "%" || c.Type != pluginsdk.TypeSensor {
		t.Errorf("cpu cap %+v", c)
	}
	if !capOf(d, "memory_total").Diagnostic || capOf(d, "memory").Diagnostic {
		t.Error("diagnostic flags")
	}
}

func capOf(d pluginsdk.Device, key string) pluginsdk.Capability {
	for _, c := range d.Capabilities {
		if c.Key == key {
			return c
		}
	}
	return pluginsdk.Capability{}
}

func TestBuildModelGuests(t *testing.T) {
	m := buildModel("abc", "en", fixtureResources(t), nil)
	vm := "pve-abc-qemu-100/"
	if r := state(m, vm+"running"); r.value["on"] != true {
		t.Errorf("running %+v", r)
	}
	if r := state(m, vm+"state"); r.value["value"] != "running" {
		t.Errorf("state %+v", r)
	}
	if r := state(m, vm+"cpu"); r.value["value"] != 25.0 {
		t.Errorf("cpu %+v", r)
	}
	if r := state(m, vm+"memory"); r.value["value"] != 50.0 {
		t.Errorf("memory %+v", r)
	}
	if r := state(m, vm+"disk_total"); r.value["value"] != 32.0 {
		t.Errorf("disk_total %+v", r)
	}
	// A VM has no used-disk figure, a container has.
	d, _ := deviceByID(m, "pve-abc-qemu-100")
	if capOf(d, "disk").Key != "" {
		t.Error("a VM must not offer the used disk space")
	}
	lxc, _ := deviceByID(m, "pve-abc-lxc-200")
	if capOf(lxc, "disk").Key == "" {
		t.Error("a container offers the used disk space")
	}
	if r := state(m, "pve-abc-lxc-200/disk"); r.value["value"] != 12.5 {
		t.Errorf("lxc disk %+v", r)
	}
	if r := state(m, "pve-abc-lxc-200/running"); r.value["on"] != false {
		t.Errorf("stopped container running %+v", r)
	}
	// State labels follow the language; the raw value stays.
	labels := capOf(d, "state").Attributes["value_labels"].(map[string]string)
	if labels["stopped"] != "Stopped" || labels["running"] != "Running" {
		t.Errorf("labels %v", labels)
	}
	de := buildModel("abc", "de", fixtureResources(t), nil)
	dd, _ := deviceByID(de, "pve-abc-qemu-100")
	if dd.Model != "Virtuelle Maschine" || capOf(dd, "state").Attributes["value_labels"].(map[string]string)["stopped"] != "Gestoppt" {
		t.Errorf("de names: %+v", dd.Model)
	}
}

func TestBuildModelButtons(t *testing.T) {
	m := buildModel("abc", "de", fixtureResources(t), nil)
	d, _ := deviceByID(m, "pve-abc-lxc-200")
	var buttons []string
	for _, c := range d.Capabilities {
		if c.Type == pluginsdk.TypeButton {
			buttons = append(buttons, c.Key)
			tg, ok := m.targets[c.ExternalID]
			if !ok || tg != (target{"lxc", "pve1", 200, c.Key}) {
				t.Errorf("target of %s = %+v", c.ExternalID, tg)
			}
		}
	}
	if strings.Join(buttons, ",") != "start,shutdown,stop,reboot" {
		t.Errorf("buttons %v", buttons)
	}
	if len(m.targets) != 8 {
		t.Errorf("%d targets, want 8 (2 guests x 4)", len(m.targets))
	}
	if _, ok := m.targets["pve-abc-n-pve1/online"]; ok {
		t.Error("a node sensor is a target")
	}
}

func TestBuildModelStorage(t *testing.T) {
	m := buildModel("abc", "de", fixtureResources(t), nil)
	if r := state(m, "pve-abc-s-local-pve1/used_percent"); r.value["value"] != 50.0 {
		t.Errorf("local used %+v", r)
	}
	// The shared storage is one device, taken from the first node's entry.
	if r := state(m, "pve-abc-s-nas/used"); r.value["value"] != 200.0 {
		t.Errorf("nas used %+v", r)
	}
	if r := state(m, "pve-abc-s-nas/online"); r.value["on"] != true {
		t.Errorf("nas online %+v", r)
	}
	d, _ := deviceByID(m, "pve-abc-s-nas")
	if d.Model != "Speicher nfs" {
		t.Errorf("model %q", d.Model)
	}
}

func TestBuildModelOddInput(t *testing.T) {
	m := buildModel("x", "de", []resource{
		{Type: "qemu", Node: "pve1", VMID: 0, Name: "no id"},
		{Type: "qemu", Node: "", VMID: 5},
		{Type: "node"},
		{Type: "storage"},
		{Type: "qemu", Node: "pve1", VMID: 7, Status: "weird"},
	}, nil)
	if len(m.devices) != 1 || m.devices[0].Name != "Virtuelle Maschine 7 (7)" {
		t.Fatalf("%+v", m.devices)
	}
	if r := state(m, "pve-x-qemu-7/state"); r.value["value"] != "weird" {
		t.Errorf("%+v", r)
	}
	// No memory size: percentages are unavailable, not 0.
	if r := state(m, "pve-x-qemu-7/memory"); r.avail != pluginsdk.Unavailable {
		t.Errorf("%+v", r)
	}
}

func TestSafeID(t *testing.T) {
	if got := safeID("pve 1/ü.x-y_z"); got != "pve_1__.x-y_z" {
		t.Error(got)
	}
}

func TestRoundAndPercent(t *testing.T) {
	if percentOf(1, 0) != 0 || percentOf(5, 2) != 100 || percentOf(-1, 2) != 0 || percentOf(1, 3) != 33.3 {
		t.Error("percentOf")
	}
	if gib(1<<30) != 1 || gib(1.5*(1<<30)) != 1.5 {
		t.Error("gib")
	}
}

func TestBuildModelCoresAndVersion(t *testing.T) {
	m := buildModel("abc", "en", fixtureResources(t), map[string]string{"pve1": "8.2.4"})
	n, _ := deviceByID(m, "pve-abc-n-pve1")
	vm, _ := deviceByID(m, "pve-abc-qemu-100")
	lxc, _ := deviceByID(m, "pve-abc-lxc-200")
	for _, tc := range []struct {
		d    pluginsdk.Device
		want float64
	}{{n, 8}, {vm, 2}, {lxc, 1}} {
		c := capOf(tc.d, "cpu_cores")
		if c.Type != pluginsdk.TypeSensor || !c.Diagnostic || c.Attributes["report_on_change"] != true || c.Name != "CPU cores" {
			t.Errorf("%s cpu_cores cap %+v", tc.d.ExternalID, c)
		}
		if r := state(m, tc.d.ExternalID+"/cpu_cores"); r.avail != pluginsdk.Available || r.value["value"] != tc.want {
			t.Errorf("%s cpu_cores %+v, want %v", tc.d.ExternalID, r, tc.want)
		}
	}
	v := capOf(n, "version")
	if v.Type != pluginsdk.TypeSensor || !v.Diagnostic || v.Name != "Proxmox version" {
		t.Errorf("version cap %+v", v)
	}
	if r := state(m, "pve-abc-n-pve1/version"); r.value["value"] != "8.2.4" {
		t.Errorf("version %+v", r)
	}
	// The offline node reports no cores and has no known version.
	o, _ := deviceByID(m, "pve-abc-n-pve2")
	if capOf(o, "cpu_cores").Key != "" || capOf(o, "version").Key != "" {
		t.Error("capabilities without data")
	}
	// Without versions and cores nothing is created; the old keys stay.
	m = buildModel("abc", "en", []resource{{Type: "node", Node: "n", Status: "online", MaxMem: 1}, {Type: "qemu", Node: "n", VMID: 3}}, nil)
	for _, id := range []string{"pve-abc-n-n", "pve-abc-qemu-3"} {
		d, _ := deviceByID(m, id)
		if capOf(d, "cpu_cores").Key != "" || capOf(d, "version").Key != "" {
			t.Errorf("%s: unexpected capability", id)
		}
		if capOf(d, "uptime").Key == "" || capOf(d, "memory_total").Key == "" {
			t.Errorf("%s: existing keys missing", id)
		}
	}
}

// The diagnostic values come last, the first capabilities stay as before
// (the first one gives the device its icon).
func TestDiagnosticCapsLast(t *testing.T) {
	m := buildModel("abc", "en", fixtureResources(t), map[string]string{"pve1": "8.2.4"})
	first := map[string]string{"pve-abc-n-pve1": "online", "pve-abc-qemu-100": "running", "pve-abc-lxc-200": "running"}
	for id, key := range first {
		d, _ := deviceByID(m, id)
		if d.Capabilities[0].Key != key {
			t.Errorf("%s: first capability %s, want %s", id, d.Capabilities[0].Key, key)
		}
	}
	vm, _ := deviceByID(m, "pve-abc-qemu-100")
	if last := vm.Capabilities[len(vm.Capabilities)-1].Key; last != "cpu_cores" {
		t.Errorf("vm last = %s", last)
	}
	n, _ := deviceByID(m, "pve-abc-n-pve1")
	if k := n.Capabilities; k[len(k)-1].Key != "version" || k[len(k)-2].Key != "cpu_cores" {
		t.Errorf("node tail = %s, %s", k[len(k)-2].Key, k[len(k)-1].Key)
	}
}
