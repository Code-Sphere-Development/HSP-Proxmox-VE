package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const bytesPerGiB = 1 << 30

// powerActions are the buttons of a VM or container, in display order.
var powerActions = []string{"start", "shutdown", "stop", "reboot"}

// target is what a button of a guest controls.
type target struct {
	kind   string // qemu or lxc
	node   string
	vmid   int
	action string
}

// report is the state of one capability.
type report struct {
	avail  pluginsdk.Availability
	reason string
	value  map[string]any
}

// model is the HomeSphere view of one cluster at one point in time.
type model struct {
	devices []pluginsdk.Device // sorted by external ID
	states  map[string]report  // by capability external ID
	targets map[string]target  // buttons by capability external ID
	nodes   int
	guests  int
	stores  int
}

func round(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	r := math.Round(v*p) / p
	if r == 0 {
		return 0 // no negative zero
	}
	return r
}

func percentOf(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return round(math.Max(0, math.Min(100, part/whole*100)), 1)
}

func gib(b float64) float64 { return round(b/bytesPerGiB, 2) }

// builder collects the devices of one model.
type builder struct {
	m      model
	locale string
	cid    string

	versions map[string]string
}

func (b *builder) t(key string) string { return text(b.locale, key) }

func (b *builder) cap(dev *pluginsdk.Device, key, typ string, opts ...func(*pluginsdk.Capability)) string {
	id := dev.ExternalID + "/" + key
	c := pluginsdk.Capability{ExternalID: id, Key: key, Name: b.t(key), Type: typ}
	for _, o := range opts {
		o(&c)
	}
	dev.Capabilities = append(dev.Capabilities, c)
	return id
}

func unit(u string) func(*pluginsdk.Capability) {
	return func(c *pluginsdk.Capability) {
		if c.Attributes == nil {
			c.Attributes = map[string]any{}
		}
		c.Attributes["unit"] = u
	}
}

func hint(h string) func(*pluginsdk.Capability) {
	return func(c *pluginsdk.Capability) { c.DisplayHint = h }
}

func diag(c *pluginsdk.Capability) { c.Diagnostic = true }

// onChange marks values that rarely change (reported only when they do).
func onChange(c *pluginsdk.Capability) {
	if c.Attributes == nil {
		c.Attributes = map[string]any{}
	}
	c.Attributes["report_on_change"] = true
}

func labels(m map[string]string) func(*pluginsdk.Capability) {
	return func(c *pluginsdk.Capability) {
		if c.Attributes == nil {
			c.Attributes = map[string]any{}
		}
		c.Attributes["value_labels"] = m
	}
}

// set records the state of capability id: available with the value, or
// unavailable (reason) when the source has no value.
func (b *builder) set(id string, value any, ok bool) {
	if !ok {
		b.m.states[id] = report{avail: pluginsdk.Unavailable, reason: pluginsdk.ReasonNoResponse}
		return
	}
	b.m.states[id] = report{avail: pluginsdk.Available, value: map[string]any{"value": value}}
}

func (b *builder) on(id string, on bool) {
	b.m.states[id] = report{avail: pluginsdk.Available, value: map[string]any{"on": on}}
}

// stateLabels are the display texts of the VM states (the raw value stays).
func (b *builder) stateLabels() map[string]string {
	m := map[string]string{}
	for _, s := range []string{"running", "stopped", "paused", "suspended", "prelaunch", "unknown"} {
		m[s] = b.t("state." + s)
	}
	return m
}

// buildModel turns /cluster/resources into devices, states and targets.
// Templates are left out. Entries with unknown types are ignored.
// versions maps a node name to its Proxmox VE version (nodes without one are
// missing).
func buildModel(cid, locale string, res []resource, versions map[string]string) model {
	b := &builder{m: model{states: map[string]report{}, targets: map[string]target{}}, locale: locale, cid: cid, versions: versions}
	seenShared := map[string]bool{}
	for _, r := range res {
		switch r.Type {
		case "node":
			b.node(r)
		case "qemu", "lxc":
			if r.Template != 0 {
				continue
			}
			b.guest(r)
		case "storage":
			if r.Shared != 0 {
				if seenShared[r.Storage] {
					continue
				}
				seenShared[r.Storage] = true
			}
			b.storage(r)
		}
	}
	sort.Slice(b.m.devices, func(i, j int) bool { return b.m.devices[i].ExternalID < b.m.devices[j].ExternalID })
	return b.m
}

// safeID reduces a name to characters that are fine in an external ID.
func safeID(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

func (b *builder) node(r resource) {
	if r.Node == "" {
		return
	}
	b.m.nodes++
	dev := pluginsdk.Device{ExternalID: "pve-" + b.cid + "-n-" + safeID(r.Node), Name: r.Node,
		Manufacturer: "Proxmox", Model: b.t("model.node")}
	online := b.cap(&dev, "online", pluginsdk.TypeBinarySensor, hint("connectivity"))
	cpu := b.cap(&dev, "cpu", pluginsdk.TypeSensor, unit("%"))
	mem := b.cap(&dev, "memory", pluginsdk.TypeSensor, unit("%"))
	memUsed := b.cap(&dev, "memory_used", pluginsdk.TypeSensor, unit("GiB"))
	memTotal := b.cap(&dev, "memory_total", pluginsdk.TypeSensor, unit("GiB"), diag)
	disk := b.cap(&dev, "disk", pluginsdk.TypeSensor, unit("%"))
	up := b.cap(&dev, "uptime", pluginsdk.TypeSensor, unit("s"))
	var cores, ver string
	if r.MaxCPU >= 1 {
		cores = b.cap(&dev, "cpu_cores", pluginsdk.TypeSensor, diag, onChange)
	}
	version := b.versions[r.Node]
	if version != "" {
		ver = b.cap(&dev, "version", pluginsdk.TypeSensor, diag, onChange)
	}
	b.m.devices = append(b.m.devices, dev)

	isOn := r.Status == "online"
	b.on(online, isOn)
	live := isOn && r.MaxMem > 0 // an offline node reports no figures
	b.set(cpu, percentOf(float64(r.CPU), 1), live)
	b.set(mem, percentOf(float64(r.Mem), float64(r.MaxMem)), live)
	b.set(memUsed, gib(float64(r.Mem)), live)
	b.set(memTotal, gib(float64(r.MaxMem)), live)
	b.set(disk, percentOf(float64(r.Disk), float64(r.MaxDisk)), live && r.MaxDisk > 0)
	b.set(up, math.Round(float64(r.Uptime)), live)
	if cores != "" {
		b.set(cores, math.Round(float64(r.MaxCPU)), true)
	}
	if ver != "" {
		b.set(ver, version, true)
	}
}

func (b *builder) guest(r resource) {
	vmid := int(r.VMID)
	if vmid < 1 || r.Node == "" {
		return
	}
	b.m.guests++
	kind := r.Type
	name := strings.TrimSpace(r.Name)
	if name == "" {
		name = b.t("model."+kind) + " " + strconv.Itoa(vmid)
	}
	dev := pluginsdk.Device{ExternalID: "pve-" + b.cid + "-" + kind + "-" + strconv.Itoa(vmid),
		Name: fmt.Sprintf("%s (%d)", name, vmid), Manufacturer: "Proxmox", Model: b.t("model." + kind)}
	running := b.cap(&dev, "running", pluginsdk.TypeBinarySensor)
	state := b.cap(&dev, "state", pluginsdk.TypeSensor, labels(b.stateLabels()))
	cpu := b.cap(&dev, "cpu", pluginsdk.TypeSensor, unit("%"))
	mem := b.cap(&dev, "memory", pluginsdk.TypeSensor, unit("%"))
	memUsed := b.cap(&dev, "memory_used", pluginsdk.TypeSensor, unit("GiB"))
	memTotal := b.cap(&dev, "memory_total", pluginsdk.TypeSensor, unit("GiB"), diag)
	// Only containers report the used disk space; for VMs Proxmox gives the
	// disk size alone (the guest agent is not asked).
	var disk string
	if kind == "lxc" {
		disk = b.cap(&dev, "disk", pluginsdk.TypeSensor, unit("%"))
	}
	diskTotal := b.cap(&dev, "disk_total", pluginsdk.TypeSensor, unit("GiB"), diag)
	up := b.cap(&dev, "uptime", pluginsdk.TypeSensor, unit("s"))
	for _, a := range powerActions {
		id := b.cap(&dev, a, pluginsdk.TypeButton)
		b.m.targets[id] = target{kind: kind, node: r.Node, vmid: vmid, action: a}
		b.m.states[id] = report{avail: pluginsdk.Available}
	}
	// Diagnostic values go last, after the buttons.
	var cores string
	if r.MaxCPU >= 1 {
		cores = b.cap(&dev, "cpu_cores", pluginsdk.TypeSensor, diag, onChange)
	}
	b.m.devices = append(b.m.devices, dev)

	st := r.Status
	if st == "" {
		st = "unknown"
	}
	b.on(running, st == "running")
	b.set(state, st, true)
	b.set(cpu, percentOf(float64(r.CPU), 1), true)
	b.set(mem, percentOf(float64(r.Mem), float64(r.MaxMem)), r.MaxMem > 0)
	b.set(memUsed, gib(float64(r.Mem)), true)
	b.set(memTotal, gib(float64(r.MaxMem)), r.MaxMem > 0)
	if disk != "" {
		b.set(disk, percentOf(float64(r.Disk), float64(r.MaxDisk)), r.MaxDisk > 0)
	}
	b.set(diskTotal, gib(float64(r.MaxDisk)), r.MaxDisk > 0)
	b.set(up, math.Round(float64(r.Uptime)), true)
	if cores != "" {
		b.set(cores, math.Round(float64(r.MaxCPU)), true)
	}
}

func (b *builder) storage(r resource) {
	if r.Storage == "" {
		return
	}
	b.m.stores++
	id := "pve-" + b.cid + "-s-" + safeID(r.Storage)
	name := r.Storage
	if r.Shared == 0 && r.Node != "" {
		id += "-" + safeID(r.Node)
		name += " (" + r.Node + ")"
	}
	mdl := b.t("model.storage")
	if r.Plugin != "" {
		mdl += " " + r.Plugin
	}
	dev := pluginsdk.Device{ExternalID: id, Name: name, Manufacturer: "Proxmox", Model: mdl}
	avail := b.cap(&dev, "online", pluginsdk.TypeBinarySensor, hint("connectivity"))
	used := b.cap(&dev, "used_percent", pluginsdk.TypeSensor, unit("%"))
	usedGiB := b.cap(&dev, "used", pluginsdk.TypeSensor, unit("GiB"))
	total := b.cap(&dev, "total", pluginsdk.TypeSensor, unit("GiB"), diag)
	b.m.devices = append(b.m.devices, dev)

	b.on(avail, r.Status == "available")
	have := r.MaxDisk > 0
	b.set(used, percentOf(float64(r.Disk), float64(r.MaxDisk)), have)
	b.set(usedGiB, gib(float64(r.Disk)), have)
	b.set(total, gib(float64(r.MaxDisk)), have)
}
