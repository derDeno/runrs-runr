# libvirt/KVM als zweiter Linux-Provider

## Webverwaltung und automatische Skalierung

Der Managed Controller verwaltet lokale und entfernte KVM-Pools parallel zu Proxmox. Jeder Linux-KVM-Host benötigt `/usr/bin/virsh`, Zugriff auf `qemu:///system` und einen eigenen Speicherbereich. Lokal läuft dort der Controllerdienst, auf entfernten Hosts nur der über SSH aufgerufene Helfer.

### Speicher und Vorlage

1. Einen kurzen absoluten Pfad als `RUNRS_LIBVIRT_ROOT` für den lokalen Controllerdienst oder den entfernten Helfer setzen, beispielsweise `/var/lib/libvirt/images/rr`. Darunter die Verzeichnisse `templates` und `pools` anlegen. Keines dieser Verzeichnisse darf ein Symlink oder für Gruppe oder andere beschreibbar sein. Der Anbieterdialog bietet libvirt an, sobald ein lokaler Speicherbereich oder mindestens ein SSH-Ziel konfiguriert ist.
2. Unter `templates/linux.raw` ein geprüftes, ausgeschaltetes Linux-x64-Abbild hinterlegen. Den [Gast vorbereiten](#gast-vorbereiten) und die öffentliche Gast-CA aus **Infrastruktur → Vorlagen** verwenden. Im Gastdienst die HTTPS-Adresse mit dem Agenten-Hostnamen und Port 9443 eintragen. Das isolierte Gastnetz für diesen Port freigeben. Im Template keine registrierten Runner, alten Anmeldungen oder Zugangsdaten speichern.
3. Das jeweilige Dienstkonto benötigt Schreibrechte unter `pools`. Dort verwaltet der Controller für jeden Pool ein gleichnamiges Verzeichnis mit Kopien, Hardlinks, Metadaten und VirtIO-Sockets. Der vollständige Socketpfad muss unter 104 Bytes bleiben. Hostrechte, verfügbaren Speicher, Hardlinks, QEMU-Zugriff und lokale Sicherheitsrichtlinien vor dem Pilotbetrieb prüfen. Das Zustandsbackup enthält keine VM-Dateien und Vorlagen.

### Remote-KVM über SSH

1. Auf dem Zielhost dieselbe Linux-Version von `runrs-runr-controller` unter `/usr/local/bin` installieren. Das dedizierte SSH-Konto benötigt die oben genannten Rechte. Der Zugriff auf den System-Hypervisor ist privilegiert. Pro Host einen eigenen Client-Schlüssel verwenden. In `authorized_keys` nur den öffentlichen Client-Schlüssel mit erzwungenem Befehl zulassen. Die Option `restrict` begrenzt unter anderem Weiterleitungen und Terminalzugriff. [OpenSSH-Dokumentation](https://man.openbsd.org/sshd.8#AUTHORIZED_KEYS_FILE_FORMAT)

   ```text
   restrict,command="/usr/bin/env RUNRS_LIBVIRT_ROOT=/var/lib/libvirt/images/rr /usr/local/bin/runrs-runr-controller -libvirt-helper" ssh-ed25519 CLIENT_PUBLIC_KEY
   ```

2. Auf dem Controller `RUNRS_LIBVIRT_REMOTES=/etc/runrs/libvirt-remotes.json` setzen. Die Datei und den unverschlüsselten privaten Schlüssel in einem geschützten Verzeichnis als reguläre Dateien ablegen. Die JSON-Datei darf für Gruppe und andere nicht beschreibbar sein. Für den Schlüssel Modus `0600` verwenden. Den öffentlichen Ed25519-Hostschlüssel unabhängig auf dem Zielhost prüfen und vollständig eintragen. Der Controller vergleicht ihn bei jeder Verbindung mit dem [festgelegten Schlüssel](https://pkg.go.dev/golang.org/x/crypto/ssh#FixedHostKey). Beide Schlüsselplatzhalter ersetzen.

   ```json
   {
     "lab": {
       "Address": "kvm01.example.org:22",
       "User": "runrs",
       "HostKey": "ssh-ed25519 HOST_PUBLIC_KEY",
       "KeyFile": "/etc/runrs/kvm01_ed25519",
       "Root": "/var/lib/libvirt/images/rr",
       "Node": "kvm01"
     }
   }
   ```

3. `Node` muss der Ausgabe von `virsh -c qemu:///system hostname` entsprechen, `Root` dem freigegebenen Pfad im erzwungenen Befehl. Jeden Host genau einmal eintragen. Doppelte Adressen oder Hostschlüssel machen die Zielliste ungültig. Einen Host nicht parallel lokal und über SSH verwalten. Auf dem Controller ist für reinen Remote-Betrieb kein `RUNRS_LIBVIRT_ROOT` erforderlich.
4. Im Anbieterdialog **SSH / lab** auswählen. Die Vorlage, die VM-Dateien und der VirtIO-Socket bleiben auf dem KVM-Host. Der Gast muss den Controller direkt über TLS erreichen. Alle Anbieter desselben SSH-Hosts teilen das Budget unter `libvirt-ssh-<Hash des Hostschlüssels>`.
5. Nach einem Restore die gleiche Zielzuordnung und das Schlüsselmaterial bereitstellen. Bei geänderten Aliasen, Adressen, Konten, Hostschlüsseln, Hostnamen oder Pfaden blockiert der bestehende Anbieter. Vor geplanten Änderungen Pools leerlaufen lassen und anschließend einen neuen Anbieter prüfen und freigeben. Der private Client-Schlüssel kann separat rotiert werden. Nach einem Verbindungsabbruch während einer Änderung zuerst Journal und Inventar abgleichen.

Für [erweiterte Manifeste](template-pruefung.md) vor der Freigabe einen einmaligen Testpool anlegen. Der folgende Ablauf beschreibt das Basismanifest.

### Vom Anbieter zum laufenden Pool

1. Bei pausiertem Scheduling **Einstellungen → Infrastruktur → Anbieter → Anbieter hinzufügen → libvirt/KVM** öffnen. Den von `virsh -c qemu:///system hostname` gemeldeten Namen, das aktive libvirt-Netzwerk, den Vorlagennamen `linux` ohne Erweiterung, die unabhängig bestätigte SHA-256-Prüfsumme, die Disk-Obergrenze und beide Versionsangaben eintragen.
2. **Verbindung prüfen** und die Vorlage nach Kontrolle freigeben. Bei der Prüfung wird die RAW-Datei auf dem KVM-Host vollständig gelesen. Ein neuer Stand erfordert eine neue Anbieterrevision und erneute Freigabe. Vor dem Austausch die zugehörigen Pools leerlaufen lassen und pausieren.
3. Unter **Ressourcenbudgets** die Kapazität für das SSH-Ziel oder für `libvirt-local` festlegen. Alle lokalen Anbieter teilen dieses Budget, auch wenn sie unterschiedliche Vorlagen oder Netzwerke nutzen. CPU, RAM, Disk und IP bleiben bis zur bestätigten Entsorgung belegt. Bei mehreren Pools werden höhere Prioritäten zuerst bedient.
4. Unter **Runner-Pools** den freigegebenen Anbieter, die Installation und die private Runner-Gruppe auswählen. Ein eigenes Label wie `rr-vm-kvm-linux` verwenden. Der Poolname beginnt mit einem Kleinbuchstaben und enthält höchstens 41 Kleinbuchstaben, Ziffern oder Bindestriche. Pro Pool gelten 1 bis 16 Instanzen, eine Obergrenze für parallele Bereitstellungen, Reserve, Klonfrist und Leerlauffrist. Für den ersten Vergleich mit einer Instanz und ohne Reserve beginnen.
5. Die inaktive Vorschau prüfen. Erst die bestätigte Aktivierung erlaubt automatische Klone, JIT-Registrierungen und endgültige Entsorgung. Scheduling separat einschalten. **Instanzen** zeigt UUID, Zustand, Revisionen, Gastmeldung und Zuordnung. Der zentrale Playwright-Cache lässt sich pro Pool einstellen.

Die Reserve besteht aus vorbereiteten, ausgeschalteten Kopien. Für wartende Jobs startet der Controller nach erneuter GitHub-Prüfung passende VMs. Jeder Klon erhält eine neue UUID. Der gemeinsame TLS-Listener ordnet parallele Gäste anhand der über VirtIO gelesenen Identität zu. Nach einem Job erfolgt ein ACPI-Shutdown. Erst wenn Domain und Socket verschwunden und die Reservierung geschlossen sind, darf die geprüfte Disk entfernt werden.

**Pause** verhindert neue Vorgänge. **Leerlaufen** baut auch die Reserve ab und lässt bereits zugewiesene Arbeit abschließen. Eine Anbietersperre pausiert seine Pools. Nach Entsperrung bewusst wieder aktivieren. Vor einem Restore den alten Controller stoppen. Den identischen Speicherpfad bereitstellen und unter **Wiederherstellung** Journal, Dateien, Instanzen und GitHub abgleichen. Eine vollständige Kopie kann nach einem Neustart ohne erneutes Kopieren bestätigt werden. Fremde Dateien, widersprüchliche Identitäten und unklare Löschungen blockieren den automatischen Fortgang. Keine Dateien oder Journalzeilen zur Umgehung der Prüfung löschen.

## Separater CLI-Pilot

Der CLI-Pilot verwaltet genau einen lokalen oder entfernten Linux-x64-Platz. Für SSH im Plan auf oberster Ebene `"Remote": "lab"` ergänzen. Unter `Machine` den Zielhost als `Node`, `<Root>/templates/linux.raw` als `Template` und `<Root>/pools/<Pool>` als `Directory` angeben. Das Poolverzeichnis vor der Vorschau auf dem Zielhost anlegen. `RemotePin` berechnet der Controller intern. GitHub- und TLS-Dateien bleiben auf dem Controller. Er kann in einem eigenen Prozess parallel zu einem verwalteten Proxmox-Controller laufen. Er verwendet dessen Journalformat, TLS-Gastbindung und JIT-Scheduler. Für den CLI-Piloten gelten die folgenden manuellen Schritte. Er verwendet ein anderes Daten- und Speicherverzeichnis als die Webverwaltung. Der Parallelbetrieb auf echter Hardware steht noch aus.

## Grenzen des Versuchs

- Einen dedizierten KVM-Laborhost mit lokalem `/usr/bin/virsh`, `qemu:///system`, q35, BIOS, ACPI und aktivem isoliertem libvirt-Netz wählen. Bei lokaler Ausführung läuft der Controller als natives Linux-Binary auf diesem Host. Der Zugriff auf den System-Hypervisor ist privilegiert. Nur vertrauenswürdige Administratoren dürfen Konfiguration, Templates oder das Zustandsverzeichnis schreiben. Keinen libvirt-Socket an einen Job durchreichen.
- Ein eigenes, leeres Datenverzeichnis und eine eigene GitHub-App-Installation mit privater Gruppe und zugelassenen Test-Repositories verwenden. Keine parallelen Controller für dieselbe Installation. Eigene TLS-Zertifikate und einen aus dem Gast erreichbaren, vom Proxmox-Listener getrennten Port einrichten. Für den Beispielpool ist die einzige Zuordnung in [github.json](../examples/github.json) `"profiles": {"vm-libvirt-linux": "rr-vm-libvirt-linux"}`. Installations- und Gruppen-ID müssen zum freigegebenen Plan passen.
- Ein exklusives lokales Speicherverzeichnis ohne Symlinks und ohne Schreibrechte für Gruppe oder andere verwenden. Hardlinks müssen möglich sein. Das Hostkonto benötigt Zugriff auf die VM-Dateien und den Kanal. Vorab die lokalen QEMU-, SELinux- oder AppArmor-Regeln für RAW-Disk und Unix-Socket prüfen. Für die virtuelle Disk Kapazität bis zur vollen Zielgröße reservieren. Keine externen Snapshots, Backing-Dateien, gemeinsam genutzten Platten oder anderen Verwalter im Pilotverzeichnis.
- Für jede Instanz eine neue UUID v4 erzeugen. Das Template ist ein ausgeschaltetes, bereinigtes Linux-RAW-Abbild. SHA-256 unabhängig prüfen und mit absolutem Pfad in die [Konfiguration](../examples/libvirt-pilot.json) eintragen. Das Ziel darf größer sein. Für die Erweiterung von Partition und ext4 im Gast steht ein [optionaler Startdienst](template-pruefung.md#dateisystem-und-netzwerk) bereit. Der Pilot kopiert die Datei vollständig und prüft beim Kopieren erneut den Digest.

## Gast vorbereiten

Die [native Linux-Einrichtung](nativer-linux-pilot.md#linux-template) für Runner, Dienstkonto, Bootstrap-CA und Agenten übernehmen. Den Dienst auf die eigene HTTPS-Adresse umstellen. QEMU-Gastdateizugriff ist hier überflüssig. Die Abhängigkeit von `qemu-guest-agent.service` in der Kopie der Unit entfernen. Der private Laufzeitordner bleibt auf Modus 0700.

Im Template die Dateien aus [examples/libvirt](../examples/libvirt/) als root installieren. Der zweite Dienst gibt ausschließlich den öffentlichen Schlüssel und die SMBIOS-UUID aus der vorhandenen Identitätsdatei über den Port `org.runrs.identity.0` aus.

```sh
install -D -m 0644 examples/libvirt/90-runrs-runr-identity.rules /etc/udev/rules.d/90-runrs-runr-identity.rules
install -D -m 0755 examples/libvirt/runrs-runr-identity /usr/local/libexec/runrs-runr-identity
install -D -m 0644 examples/libvirt/runrs-runr-identity.service /etc/systemd/system/runrs-runr-identity.service
systemctl enable runrs-runr-guest.service runrs-runr-identity.service
```

Der Controller liest die Identität vor und nach dem TLS-Handshake. UUID, Schlüsselbesitz, aktuelle Domain und unbenutzte Generation müssen zusammenpassen. Die VM erhält maximal einen JIT-Auftrag. Bei Schlüsselwechsel, fremder Domain, nicht lesbarem Inventar oder geänderter Zuordnung bleibt der Auftrag gesperrt.

## Pilot ausführen

Alle Platzhalter sowie Agenten- und Runner-Versionen im Beispiel ersetzen. Vorab `virsh -c qemu:///system hostname` mit `Machine.Node` abgleichen. Beim ersten Durchlauf die ausgegebene Vorschau inklusive Ziel, Gruppe, Ressourcen und Digest prüfen. Die Freigabe an genau diesen Stand binden.

```sh
pilot() {
  runrs-runr-controller -data /var/lib/runrs/libvirt-pilot \
    -libvirt-pilot /etc/runrs/libvirt-pilot.json -libvirt-action "$@"
}
pilot preview
```

Nach Prüfung den ausgegebenen Wert von `Approval` in der Shell als `approval` setzen. Jeden Schritt einzeln ausführen und bei Fehlern anhalten.

```sh
pilot clone -approve-plan "$approval"
pilot status
pilot start -approve-plan "$approval"
pilot run -approve-plan "$approval"
```

Den manuellen Pilotjob ausschließlich mit Gruppe und Label dieses Pools auslösen. `run` direkt nach dem Boot starten, damit die kurzlebige Gastanmeldung noch gültig ist. Nach Abschluss oder bei Verbindungsabbruch zuerst den tatsächlichen Jobstatus kontrollieren. Erst nach Ende der Arbeit herunterfahren.

```sh
pilot stop -approve-plan "$approval"
pilot reconcile -approve-plan "$approval"
pilot status
pilot delete -approve-plan "$approval"
```

Die Domain ist temporär. Nach dem ACPI-Shutdown muss sie verschwunden sein. Die lokale Kopie bleibt bis zur expliziten Löschfreigabe erhalten. Die Datei `.pin` ist ein zweiter Verzeichniseintrag für dieselbe Disk. Eine ersetzte Datei, ein verbliebener Socket, fremde Diskreferenzen oder offene Reservierungen verhindern die Entsorgung. Es gibt keinen erzwungenen Stopp.

## Störungen und Abnahme

`status` zeigt den Journaleintrag und die aktuelle Beobachtung. Bei verlorenem Start- oder Stoppergebnis bestätigt derselbe Befehl nur einen bereits nachweisbaren Abschluss. Eine ausstehende Mutation wird nicht erneut gesendet. Teilkopien, unklare Löschungen und Restore-Sperren erfordern eine manuelle Prüfung von Inventar, Dateien, Journal und GitHub. Kein Zurücksetzen durch Löschen der Datenbank. Die Proxmox-Restore-Freigabe gilt nicht für dieses separate Labor.

Bei der Live-Abnahme je einen eigenen Testjob für Proxmox und libvirt gleichzeitig anfordern. Für beide die Instanz-ID, UUID, das Label, die Runner-ID und den Abschluss prüfen. Dann einen Provider unerreichbar machen. Der andere muss seine Arbeit fortsetzen, während die betroffene Anfrage auf ihrer ursprünglichen Route bleibt. Danach mit einer fremden Kontroll-VM und einer ausgetauschten Disk gegenprüfen. Erst nach bestätigter Bereinigung neue Durchläufe mit frischer UUID erlauben.

Technische Referenzen sind die [virsh-Befehle](https://libvirt.org/manpages/virsh.html) und das [libvirt-Domainformat](https://libvirt.org/formatdomain.html).
