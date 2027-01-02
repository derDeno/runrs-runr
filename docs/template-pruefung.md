# Erweiterte Linux-Manifeste und Vorlagentests

Die Webverwaltung unterstützt Proxmox sowie lokales und entferntes libvirt. Jeder Anbieter hat eine aktive Vorlage. Um zwei Revisionen parallel zu betreiben, getrennte Anbieter und Pools mit eigenen Labels und bei Proxmox getrennten VMID-Bereichen verwenden. Gemeinsame Ressourcenbudgets gelten auch für Tests.

## Vorbereitung

Für bestehende Basismanifeste bleibt der bisherige Ablauf erhalten. Vor dem Wechsel den neuen Linux-Agenten im bereinigten Abbild installieren. Der Controller fordert die erweiterten Daten ausschließlich für erweiterte Manifeste an. Ein alter Agent kann diese Prüfung nicht bestehen.

- Den Zugang zur Vorlage und die Gastidentität wie im [Proxmox-Pilot](vm-pools-web.md) oder im [KVM-Pilot](libvirt-pilot.md) vorbereiten. Für einen unbeaufsichtigten Proxmox-Test ist das separate ACL-Token für den automatischen Gastdateizugriff erforderlich. Bei KVM den VirtIO-Kanal einrichten.
- Den Agenten-Hostnamen und die Gast-CA im Abbild konfigurieren. Der Gast muss den Controller über TLS auf TCP 9443 erreichen. Die erfolgreiche Anmeldung prüft diesen Verbindungsweg einschließlich Zertifikat. Sie sagt nichts über die Erreichbarkeit anderer Dienste aus.
- Eine Installation mit privater Gruppe und einem eigenen Label bereitstellen. Für den Test gelten dieselben Routing-, Budget- und Restore-Sperren wie bei automatischen Pools. Der Test ignoriert die Jobwarteschlange und registriert keinen Runner.

## Ablauf

1. Betroffene Pools leerlaufen lassen und pausieren. Scheduling ausschalten. Unter **Einstellungen → Infrastruktur → Vorlagen → Manifest bearbeiten** die Mindestwerte, Werkzeuge und optional SHA-256-Prüfsummen für die installierten Dateien des Agenten und von `/opt/runrs-runr/runner/bin/Runner.Listener` eintragen. Prüfsummen aus einem vertrauenswürdigen Build übernehmen. Die Archive der Distribution haben andere Prüfsummen.
2. **Neue Revision speichern** setzt vorhandene Prüfung und Freigabe zurück. **Vorlage prüfen** kontrolliert die Providerdaten. Die so geprüfte Revision steht zunächst für einen Testpool zur Verfügung.
3. Unter **Runner-Pools** den Anbieter wählen und eine Vorschau speichern. **Vorlagentest ohne JIT** erlaubt einen Klon und keine Reserve. Erst nach Bestätigung der Aktivierung und Einschalten des Schedulings darf der Controller die VM erstellen. Der Test funktioniert auch ohne wartenden Job.
4. Unter **Instanzen** den Fortschritt verfolgen. Unter **Vorlagen** stehen der letzte Test mit Instanzlink, erkannte Werkzeuge, vCPU, sichtbarer RAM, freier Speicherplatz, Ergebnis und VM-Zustand. Bei einer unterbrochenen Prüfung können Messwerte fehlen. Nach der Prüfung fährt der Controller den Gast herunter und entsorgt ihn über die regulären Eigentumsprüfungen. Unklare Operationen zuerst unter **Wiederherstellung** prüfen.
5. Nach bestätigter Löschung den Testpool pausieren und Scheduling ausschalten. Bei Fehlern die Ursache beheben und den Test erneut aktivieren. Bei einer geänderten Vorlage den Anbieter aktualisieren und die neue Revision prüfen. Nur die letzte bestandene und entsorgte Test-VM derselben Manifestrevision erlaubt die Freigabe.
6. **Vorlage freigeben** prüft die Providerdaten erneut. Den pausierten Testpool bearbeiten, die produktiven Limits und das Routing prüfen, eine neue Vorschau speichern und bewusst aktivieren. Die Freigabe allein startet keine Jobs.

## Umfang der Prüfung

Die Poolvorschau erzwingt die Mindestwerte für vCPU, konfigurierten RAM und Disk. Für den Gast gelten zusätzlich die angeforderten CPUs, den konfigurierten verfügbaren RAM (Standard 256 MiB) und die konfigurierte freie Kapazität am Runner-Verzeichnis (mindestens 1024 MiB). Der Linux-Kernel kann weniger RAM als die konfigurierte VM-Größe melden.

Der Controller vergleicht Betriebssystem, Architektur, Agenten- und Runner-Version, Runner-Pfad und die angegebenen Prüfsummen. Der Gast meldet die Ausführbarkeit von Git, curl, jq, tar, unzip und Node.js im Runner-Suchpfad. Er schreibt und entfernt eine temporäre Datei im Runner-Verzeichnis. Die Uhr darf maximal zwei Minuten vom Controller abweichen. Standardmäßig bleiben sudo und Docker ausgeschlossen. [Vertrauensklassen und erweiterte Gastkonfiguration](gast-vertrauen.md) beschreiben die kontrollierte Freigabe sowie die optionale Runner-Zeitzone. Die Messwerte stammen aus dem Gast und sind kein unabhängiger Nachweis der Herkunft des Abbilds.

Die Prüfungen laufen auch bei jedem regulären Klon mit erweitertem Manifest vor der Reservierung. Fehler verhindern die JIT-Übergabe. Der automatische Pool wartet bei einem protokollierten Prüfungsfehler eine Minute vor weiteren Starts. Testläufe und ihre Ergebnisse bleiben in `pilot.db` erhalten. Ein Neustart wiederholt einen bereits beanspruchten Test derselben Poolrevision nicht.

## Dateisystem und Netzwerk

Die zusätzlichen Prüfungen sind einzeln im erweiterten Manifest wählbar. Bestehende Revisionen behalten ihre bisherigen Anforderungen. Vor der Aktivierung den Linux-Agenten und bei Remote-KVM den libvirt-Helfer aktualisieren. Anschließend eine neue Revision speichern, mit einem Testklon prüfen und freigeben. Fehlende Nachweise sperren die Jobübergabe.

### ext4 beim Start vergrößern

Nur in einer gesicherten, für Einwegklone bestimmten Linux-Vorlage einrichten. Der Dienst läuft bei jedem Start der damit ausgestatteten VM als root, unabhängig vom Häkchen im Manifest. Das Häkchen fordert den Nachweis beim Agenten an. Die Runner-Rechte bleiben unverändert.

Unterstützt werden KVM und QEMU mit direkt eingehängter letzter ext4-Partition auf sd- oder vd-Laufwerken mit 512 Byte logischer Sektorgröße. Das Runner-Verzeichnis muss auf demselben Dateisystem liegen. LVM, verschlüsselte Volumes, separate Runner-Mounts und andere Dateisysteme sind ausgenommen. Unter Ubuntu 24.04 werden cloud-guest-utils, e2fsprogs, util-linux und udev benötigt. In der Vorlage nur einen Mechanismus zur Vergrößerung aktivieren. Bei cloud-init die parallele Erweiterung mit `growpart: {mode: off}` und `resize_rootfs: false` deaktivieren.

Im vorbereiteten Gast vor dem Versiegeln mit Root-Rechten installieren. Der Gastdienst aus [dem Beispiel](../examples/runrs-runr-guest.service) muss vorhanden sein.

```sh
install -D -o root -g root -m 0755 examples/runrs-grow-root.sh /usr/local/libexec/runrs-grow-root
install -o root -g root -m 0644 examples/runrs-grow-root.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable runrs-grow-root.service
```

Der Dienst verwendet bei mehr als 16 MiB ungenutztem Platz am Disk-Ende [growpart](https://manpages.ubuntu.com/manpages/noble/man1/growpart.1.html). Er prüft die vom Kernel gemeldete Partition erneut und erweitert ext4 mit [resize2fs](https://manpages.ubuntu.com/manpages/noble/man8/resize2fs.8.html). Der Agent gleicht die Messung unter `/run/runrs-root/geometry` mit dem gemounteten Gerät und der sichtbaren Kapazität ab. Der Controller erwartet die absolute Diskgröße der Poolvorschau, höchstens 16 MiB Rest am Ende und weniger als 64 KiB Differenz zwischen Partition und Dateisystem. Die Prüfung des freien Platzes bleibt zusätzlich aktiv.

Scheitert der Dienst, startet der Gastagent nicht. Der Controller erkennt das über das Zeitlimit der Gastanmeldung. Im Testklon mit `journalctl -u runrs-grow-root.service -b` prüfen. Bei einer teilweise erweiterten Disk die Vorlage korrigieren und einen neuen Klon testen.

### Netzwerkzugriff

- Die Gastprüfung verwendet die lokale Adresse der TLS-Verbindung zum Controller. Die MAC der aktiven Schnittstelle muss zum laufenden Klon passen. Proxmox prüft zusätzlich den Unterschied zur Vorlage. Für alle erfolgreich geprüften Instanzen mit Netzwerkprüfung bleibt ein SHA-256-Wert der MAC bis zur bestätigten Löschung reserviert. Der Prüfbericht enthält weder IP noch MAC im Klartext.
- Optional den erwarteten IPv4- oder IPv6-Bereich als Netzpräfix angeben, etwa `10.42.0.0/16`. Bei NAT gilt die Adresse innerhalb des Gasts. Für DHCP muss [networkctl](https://github.com/systemd/systemd/blob/v255/src/network/networkctl.c) auf dem zugehörigen Interface genau diese Adresse mit [DHCPv4 oder DHCPv6 als Quelle](https://github.com/systemd/systemd/blob/v255/src/network/networkd-json.c) melden. Für statische Adressen, SLAAC oder NetworkManager diese Option deaktiviert lassen.
- Die unabhängige GitHub-Prüfung verlangt Namensauflösung und direkte TLS-Verbindungen zu `github.com` und `api.github.com` auf Port 443 mit Systemvertrauensspeicher und Hostnamenprüfung. Sie sendet keine HTTP-Anfragen oder Zugangsdaten. Ein reiner HTTP-Proxy genügt dafür nicht. Weitere Actions-Endpunkte, Artefaktdownloads und die GitHub-Berechtigungen bleiben separat zu prüfen.
