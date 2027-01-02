# Vertrauensklassen für native Linux-Gäste

Die Klassen gelten für die verwalteten Proxmox- und libvirt-Pools einschließlich Remote-KVM. Bestehende Manifeste, der CLI-Pilot und der Gastdienst ohne zusätzliche Optionen bleiben unprivilegiert. Jeder Job erhält eine eigene VM. Die erweiterten Klassen setzen den aktuellen Controller, einen aktualisierten Agenten und einen vollständigen [Vorlagentest](template-pruefung.md) voraus.

| Auswahl im Manifest | Argument im Gastdienst | Label für den Pool |
| --- | --- | --- |
| Unprivilegiert | entfällt | z. B. `rr-vm-linux` |
| Docker | `-guest-trust docker` | `rr-vm-docker-<name>` |
| sudo | `-guest-trust sudo` | `rr-vm-sudo-<name>` |
| Docker + sudo | `-guest-trust docker-sudo` | `rr-vm-docker-sudo-<name>` |

**Vertrauensgrenze ist die gesamte VM.** Bereits der Zugriff auf den Socket eines als root laufenden Docker-Daemons kann Kontrolle über das System geben. Den Daemon ausschließlich im Gast betreiben. Niemals einen Socket des Hypervisors, Host-Dateisysteme oder dauerhafte Zugangsdaten einbinden. Die Klassen beschreiben die anfänglich bereitgestellten Werkzeuge. Wer den Gast kontrolliert, kann dessen Konfiguration während des Jobs verändern. [Docker-Hinweise zur Gruppe docker](https://docs.docker.com/engine/install/linux-postinstall/)

## Freigabe und Routing

1. Für privilegierte Workflows eine getrennte private Runner-Gruppe mit ausschließlich vertrauenswürdigen Repositorys und kontrollierten Workflow-Änderungen wählen. Der Controller verwendet pro Installation eine Gruppe. Wenn sich die Vertrauensbereiche unterscheiden, getrennte Installationen verwenden. Keine fremden Pull Requests oder ungeprüften Eingaben als Code ausführen. GitHub kann jedem berechtigten Repository einen passenden Runner zuteilen. [GitHub-Empfehlungen für selbst gehostete Runner](https://docs.github.com/en/actions/reference/security/secure-use)
2. Für jede Klasse ein eigenes bereinigtes Abbild erstellen. Unter **Infrastruktur → Vorlagen → Manifest bearbeiten** die Klasse passend zum Gastdienst wählen. Eine Änderung setzt die bisherige Freigabe zurück. Die Weboberfläche installiert keine Pakete und verändert keine Systemrechte im Gast.
3. Unter **Runner-Pools** ein neues Label mit passendem Präfix verwenden. Ein bereits mit anderen Rechten genutztes Label kann keine erweiterten Rechte erhalten. Die angezeigte Repository-Auswahl vor jeder Vorschau ausdrücklich bestätigen. Erweiterte Klassen verwenden die automatische Entsorgung. Änderungen der Gruppe oder der Repository-IDs erfordern eine neue Vorschau. Vor solchen Änderungen betroffene Pools leerlaufen lassen und pausieren.
4. Eine Test-VM ohne JIT aktivieren. Nach erfolgreicher Prüfung und Entsorgung die Vorlage freigeben, den Pool für Jobs neu konfigurieren und aktivieren. Für Proxmox das separate ACL-Token für den automatischen Gastdateizugriff verwenden. Bei abweichenden Rechten die Vorlage überprüfen und neu testen. Es gibt keinen Wechsel auf eine andere Klasse bei fehlender Kapazität.

## Gastdienst im isolierten Abbild

Vom [Linux-Template](nativer-linux-pilot.md#linux-template) und der [Basis-Unit](../examples/runrs-runr-guest.service) ausgehen. Änderungen ausschließlich in der Kopie für die jeweilige Klasse vornehmen. Dienstkonto `rrguest`, eigene Gruppe, einmaliger Start und leeres Arbeitsverzeichnis bleiben erhalten. Den Parameter aus der Tabelle in der Zeile `ExecStart` unmittelbar nach `-native-guest` ergänzen. Der Agent startet immer ohne effektive Linux-Capabilities und mit einer von null verschiedenen UID und GID.

### Docker

Docker Engine und die CLI unter `/usr/bin/docker` im Gast installieren. Im Abschnitt `[Unit]` der Gast-Unit `Requires=docker.service` und `After=docker.service` ergänzen. Im Abschnitt `[Service]` die Gruppe des lokalen Sockets mit `SupplementaryGroups=docker` zuweisen. Für die reine Docker-Klasse `NoNewPrivileges=yes` und die leere `CapabilityBoundingSet=` beibehalten.

Der Agent erwartet unter `/run/docker.sock` einen root-eigenen Unix-Socket mit eigener Gruppe und ohne Rechte für andere. `/var/run/docker.sock` muss auf denselben Socket zeigen. Der Agent prüft die Verbindung und die Serverversion. Der Runner erhält `DOCKER_HOST=unix:///run/docker.sock`. Keine weiteren Zusatzgruppen, Podman-Sockets oder TCP-Daemons vorsehen.

### sudo

Für diesen Gast eine eigene Dienstdatei aus der Basis-Unit ableiten. `NoNewPrivileges=no` setzen und die Zeile `CapabilityBoundingSet=` aus dieser Kopie entfernen. Falls der Job Systempakete installieren soll, auch den Schreibschutz `ProtectSystem=strict` in dieser Kopie anpassen. Die lokale sudo-Richtlinie für das Dienstkonto durch den Betreiber einrichten und auf die benötigten Vorgänge begrenzen. Der feste Nachweis `/usr/bin/sudo -n -- /usr/bin/id -u` muss ohne Passwort die UID 0 liefern. Der Nachweis prüft diesen Aufruf, nicht jede denkbare Paketinstallation. Eine allgemeine Mitgliedschaft in der Gruppe sudo ist nicht vorgesehen. [Linux-Dokumentation zu NoNewPrivileges](https://docs.kernel.org/userspace-api/no_new_privs.html) und [systemd-Ausführungsoptionen](https://man7.org/linux/man-pages/man5/systemd.exec.5.html)

Für **Docker + sudo** beide Abschnitte anwenden und genau einmal `-guest-trust docker-sudo` setzen. Die reine sudo-Klasse erwartet keinen Docker-Socket.

## Erweiterte Gastkonfiguration

- **Mindestens verfügbarer RAM** wird in MiB angegeben. Der Standard beträgt 256 MiB. Der Wert muss unterhalb der konfigurierten RAM-Mindestgröße liegen. Er wird beim Gastcheck und bei der Reservierung berücksichtigt.
- **Zeitzone des Runners** kann leer bleiben oder eine auf Controller und Gast verfügbare Zone wie `Europe/Berlin` oder `UTC` enthalten. Der Agent prüft die Zone und setzt `TZ` für den Runner-Prozess. Systemuhr und Systemzeitzone bleiben unverändert. Für regionale Zonen die Zeitzonendaten installieren.
- Der Prüfbericht enthält den verfügbaren RAM und die gemeldeten Rechte. Die Klasse muss vor dem Job und bei jeder Statusmeldung zum Manifest passen. Der Agent kontrolliert die erweiterten Rechte beim Dienststart und erneut bei der Vorbereitung. Die Entsorgung erfolgt über den Provider. Ein Gastbericht allein gibt eine VM nicht zur Wiederverwendung frei.
