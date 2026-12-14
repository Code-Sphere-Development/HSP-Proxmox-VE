# HSP-Proxmox-VE

Proxmox-VE-Plugin für [HomeSphere](https://github.com/Code-Sphere-Development/HomeSphere). Es verbindet sich über die
REST-API mit einem Proxmox-Server oder -Cluster und zeigt Knoten, virtuelle Maschinen, LXC-Container und Speicher als
Geräte an. VMs und Container lassen sich starten, herunterfahren, hart stoppen und neu starten.

Plugin-ID: `proxmox`

## Was das Plugin anzeigt

| Gerät | Fähigkeiten |
|---|---|
| Knoten | Online (Konnektivität), CPU %, Arbeitsspeicher % und GiB, Festplatte % (Root-Dateisystem), Laufzeit; Gesamt-RAM, CPU-Kerne und Proxmox-Version als Diagnose |
| VM / Container | Läuft (an/aus), Zustand (running, stopped, paused …), CPU %, Arbeitsspeicher % und GiB, Laufzeit, Festplatte % (nur Container), Schaltflächen **Starten**, **Herunterfahren**, **Stoppen (hart)**, **Neustarten**; Gesamt-RAM, Plattengröße und CPU-Kerne als Diagnose |
| Speicher | Verfügbar (Konnektivität), belegt % und GiB; Größe als Diagnose. Gemeinsame Speicher (shared) erscheinen einmal, lokale je Knoten |

Vorlagen (Templates) werden ausgelassen. Ein ausgefallener Knoten zeigt „offline“, seine Messwerte sind „nicht
verfügbar“ (nicht 0). Ist Proxmox nicht erreichbar, sind alle Fähigkeiten der Verbindung mit einem Grund (z. B.
„Token abgelehnt“) nicht verfügbar; im Log steht eine Warnung je Änderung des Fehlers, keine Dauerwarnung. Gelöschte VMs
verschwinden aus HomeSphere, neue erscheinen beim nächsten Abruf.

Es gibt mehrere Verbindungen nebeneinander (mehrere Cluster oder Einzelserver).

## Hinzufügen über „Gerät hinzufügen“

1. In Proxmox einen API-Token anlegen (siehe unten).
2. In HomeSphere **Gerät hinzufügen → Proxmox VE hinzufügen**.
3. Adresse des Servers eintragen (`pve.local`, `192.168.1.10:8006` oder `https://pve.local:8006`; ohne Port gilt 8006).
4. Token-ID (`benutzer@realm!name`) und Secret eintragen, **Verbinden und hinzufügen** drücken.
5. Nutzt der Server ein selbst signiertes Zertifikat (der Normalfall bei Proxmox), zeigt das Plugin den
   SHA-256-Fingerabdruck. Vergleiche ihn mit dem in Proxmox unter *Knoten → System → Zertifikate* und bestätige das
   Vertrauen ausdrücklich. Das Plugin akzeptiert danach genau dieses Zertifikat (Pinning) und nichts anderes. Ist das
   Zertifikat dagegen von einer bekannten CA, ist nichts zu bestätigen.
6. Erneut **Verbinden und hinzufügen** drücken. Das Plugin prüft den Token (Version und Ressourcenliste), speichert die
   Verbindung und legt die Geräte an.

Die Seite **Proxmox VE** (Verwaltung → Erweiterungen) listet alle Verbindungen nach Namen sortiert mit Status und
Inhalt; **Entfernen** löscht die Verbindung samt Geräten. Nach einer beabsichtigten Zertifikatsänderung am Server
(Status „Zertifikat hat sich geändert“) die Verbindung entfernen und neu hinzufügen.

Eine automatische Suche im Netz gibt es nicht: Proxmox sendet keine Erkennungsnachrichten (mDNS/SSDP), und die Adresse
und der Token sind ohnehin nötig.

## API-Token anlegen

In Proxmox unter *Datacenter → Berechtigungen → API-Tokens → Hinzufügen*:

- **Nur ansehen:** Benutzer z. B. `homesphere@pve`, Token-Name `ro`. Den Haken „Privilege Separation“ gesetzt lassen und
  dem Token unter *Berechtigungen* für Pfad `/` mit Propagieren die Rolle **PVEAuditor** geben. Damit zeigt das Plugin
  alles an; die Schaltflächen melden „Dem Token fehlt die Berechtigung“.
- **Zusätzlich steuern:** dem Token (oder Benutzer) auf `/vms` (oder einzelne `/vms/<id>`) die Rolle **PVEVMUser** geben;
  sie enthält `VM.PowerMgmt` für Starten, Herunterfahren, Stoppen und Neustarten. Sicherer ist, nur die VMs
  freizugeben, die HomeSphere steuern soll.

Das Secret wird nur einmal von Proxmox angezeigt. Das Plugin speichert es in seinem Datenverzeichnis
(`clusters.json`, Rechte 0600, atomar geschrieben) und gibt es nie wieder aus: nicht im Log, nicht in Fehlern, nicht in
Antworten der Seite.

## Konfiguration

| Feld | Standard | Bedeutung |
|---|---|---|
| `poll_seconds` | 30 | Abfrageintervall (10–3600). Nach einer Schaltfläche fragt das Plugin 30 Sekunden lang alle 3 Sekunden ab, damit das Ergebnis sofort sichtbar ist. |

Alle Daten holt das Plugin mit einer einzigen Anfrage (`/cluster/resources`) je Verbindung.

## Docker

Das Plugin braucht nur ausgehenden Zugriff auf Port 8006 der Proxmox-Server. Host-Netzwerk ist nicht nötig (es gibt keine
Erkennung im LAN). Läuft HomeSphere im Container, muss der Proxmox-Host vom Container aus auflösbar und erreichbar sein.

## Grenzen

- Nur API-Token, keine Anmeldung mit Benutzer und Passwort (kein Ticket/CSRF).
- Keine Steuerung der Knoten (Herunterfahren/Neustart), keine Snapshots, Backups oder Migration.
- VMs: Die belegte Festplatte meldet Proxmox ohne Gast-Agent nicht; es gibt nur die Größe. Container melden sie.
- Das Zertifikat wird fest angeheftet; wird es in Proxmox erneuert, muss die Verbindung neu hinzugefügt werden.
- Proxy-Umgebungsvariablen werden bewusst nicht benutzt: der Token geht direkt an den Server.

## Was geprüft ist und was nicht

Geprüft (automatische Tests mit lokalen Fake-Servern, ohne echten Proxmox):

- API-Client gegen einen TLS-Fake: Token-Header, Pinning (richtig, falsch, fehlend), Zertifikat über Vertrauensanker,
  Fehlercodes 401/403/404/500, kein Folgen von Weiterleitungen, Größenlimit, Secret nicht in Fehlertexten.
- Abbildung von `/cluster/resources` auf Geräte und Zustände (Knoten online/offline, VM, Container, Template,
  gemeinsame und lokale Speicher), Namen auf Deutsch und Englisch.
- Hinzufügen, Auflisten, Entfernen, Persistenz über Neustarts, Doppelte, Fehlerfälle, Secret nie in Ergebnissen/Logs.
- Ausfall und Wiederkehr (eine Warnung je Änderung), Befehle samt Fehlerabbildung, Seite im Sandbox-iframe.

**Nicht gegen einen echten Proxmox getestet** und aus der API-Dokumentation und bekanntem Verhalten abgeleitet:

- Die genauen Felder von `/cluster/resources` und `/cluster/status` auf verschiedenen Proxmox-Versionen (gebaut gegen
  das Format von Proxmox VE 8; die Felder werden tolerant gelesen).
- Das Verhalten der Rechte (PVEAuditor, PVEVMUser) und der Fehlermeldungen in der Praxis.
- Die Aufgaben-ID, die Proxmox auf Start/Stopp zurückgibt, wird nicht abgewartet; ob ein Start gelingt, zeigt der
  nächste Abruf. Meldet Proxmox sofort einen Fehler (z. B. „already running“), erscheint er in HomeSphere.
- Das Zertifikat-Pinning gegen das echte Proxmox-Zertifikat (der Fingerabdruck ist der SHA-256 des Blattzertifikats,
  wie ihn Proxmox anzeigt).

## Installation

In HomeSphere: Verwaltung → Erweiterungen → Plugins → **Von GitHub installieren** →
`Code-Sphere-Development/HSP-Proxmox-VE`. Releases (linux/amd64, linux/arm64, darwin/arm64) entstehen bei einem Tag
`v<version>`, passend zur Version in `plugin/plugin.yaml`.

## Entwicklung

```sh
make build                                   # baut plugin/plugin-proxmox
make test
make check SMARTHOME=/pfad/zu/smarthome      # market pack prüft das Manifest
make package SMARTHOME=/pfad/zu/smarthome    # Pakete in dist/
```

Das SDK kommt über `go.work` (`replace`) aus dem HomeSphere-Checkout.

## Logo

Das Logo (`plugin/ui/logo.svg`) stammt von [Simple Icons](https://simpleicons.org) (CC0). Die Marke gehört ihrem jeweiligen Inhaber; die Nutzung des Logos bedeutet keine Verbindung zum Inhaber.
