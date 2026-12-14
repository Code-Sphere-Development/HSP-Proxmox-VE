package main

import "strings"

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

var textDE = map[string]string{
	"online": "Online", "cpu": "CPU", "memory": "Arbeitsspeicher", "memory_used": "Arbeitsspeicher belegt",
	"memory_total": "Arbeitsspeicher gesamt", "disk": "Festplatte", "disk_total": "Festplattengröße", "uptime": "Laufzeit", "cpu_cores": "CPU-Kerne", "version": "Proxmox-Version",
	"running": "Läuft", "state": "Zustand",
	"start": "Starten", "shutdown": "Herunterfahren", "stop": "Stoppen (hart)", "reboot": "Neustarten",
	"used_percent": "Belegt", "used": "Belegt (GiB)", "total": "Größe",
	"model.node": "Proxmox-Knoten", "model.qemu": "Virtuelle Maschine", "model.lxc": "LXC-Container", "model.storage": "Speicher",
	"state.running": "Läuft", "state.stopped": "Gestoppt", "state.paused": "Pausiert", "state.suspended": "Angehalten",
	"state.prelaunch": "Startet", "state.unknown": "Unbekannt",
	"reason.unreachable": "Proxmox nicht erreichbar", "reason.certificate_untrusted": "Zertifikat nicht vertrauenswürdig",
	"reason.certificate_changed": "Zertifikat hat sich geändert", "reason.auth_failed": "Token abgelehnt",
	"reason.permission_denied": "Token ohne Berechtigung", "reason.not_proxmox": "Antwort nicht von Proxmox",
	"reason.api_error": "Proxmox-Fehler",
}

var textEN = map[string]string{
	"online": "Online", "cpu": "CPU", "memory": "Memory", "memory_used": "Memory used",
	"memory_total": "Memory total", "disk": "Disk", "disk_total": "Disk size", "uptime": "Uptime", "cpu_cores": "CPU cores", "version": "Proxmox version",
	"running": "Running", "state": "State",
	"start": "Start", "shutdown": "Shut down", "stop": "Stop (hard)", "reboot": "Reboot",
	"used_percent": "Used", "used": "Used (GiB)", "total": "Size",
	"model.node": "Proxmox node", "model.qemu": "Virtual machine", "model.lxc": "LXC container", "model.storage": "Storage",
	"state.running": "Running", "state.stopped": "Stopped", "state.paused": "Paused", "state.suspended": "Suspended",
	"state.prelaunch": "Starting", "state.unknown": "Unknown",
	"reason.unreachable": "Proxmox unreachable", "reason.certificate_untrusted": "Certificate not trusted",
	"reason.certificate_changed": "Certificate changed", "reason.auth_failed": "Token rejected",
	"reason.permission_denied": "Token lacks permission", "reason.not_proxmox": "Answer not from Proxmox",
	"reason.api_error": "Proxmox error",
}

// text returns the name with the given key in the locale (normalized here).
func text(locale, key string) string {
	if normalizeLocale(locale) == "en" {
		return textEN[key]
	}
	return textDE[key]
}
