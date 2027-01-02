# Nativer Linux-Pilot mit einmaliger JIT-Registrierung

Für den Managed Controller gibt es eine [Anleitung zur Weboberfläche](vm-pools-web.md). Die folgenden Schritte beschreiben den separaten CLI-Betrieb.

Dieser Versuch verwendet einen festen [Proxmox-Pilotklon](proxmox-pruefung.md), eine GitHub-App mit genau einer Installation, ein explizites Profil und einen Slot. Für das Labor ein eigenes Datenverzeichnis und eine private Testorganisation mit isolierter Runner-Gruppe verwenden. Der normale Controller muss für dieses Datenverzeichnis angehalten sein. Die CLI hält die Controller- und Operatorsperren bis zum Ende. Es gibt keine automatische Skalierung.

## Linux-Template

Der CLI-Pilot verwendet ein unprivilegiertes Abbild. Für verwaltete VM-Pools mit Docker oder sudo gelten zusätzlich die [Vertrauensklassen für Linux-Gäste](gast-vertrauen.md).

1. Auf einem sauberen Ubuntu-Gast systemd, QEMU Guest Agent, Git, curl, jq, CA-Zertifikate, tar und die Laufzeitbibliotheken des Runners installieren. Den QEMU Guest Agent auch in Proxmox aktivieren. Netzwerk, DNS, synchronisierte Uhr und ausgehenden TLS-Zugang zum Controller und zu GitHub sicherstellen.
2. Den Linux-Agenten als root-eigene ausführbare Datei unter `/usr/local/bin/runrs-runr-agent` installieren. Die öffentliche Bootstrap-CA nach `/etc/runrs-runr/bootstrap-ca.pem` kopieren. Für den Runner ein gesperrtes Dienstkonto ohne Zusatzgruppen, sudo, Docker oder Podman verwenden. Beispiel für Linux x64 vom Repository-Stamm aus, als root im Template ausführen.

```sh
useradd --system --user-group --home-dir /opt/runrs-runr --shell /usr/sbin/nologin rrguest
install -d -o rrguest -g rrguest -m 0700 /opt/runrs-runr /opt/runrs-runr/runner
archive=$(sh images/linux/fetch-actions-runner.sh linux-x64 /tmp) || exit 1
tar -xzf "$archive" -C /opt/runrs-runr/runner --no-same-owner
chown -R rrguest:rrguest /opt/runrs-runr/runner
/usr/local/bin/runrs-runr-agent -version
(cd /opt/runrs-runr/runner && runuser -u rrguest -- ./bin/Runner.Listener --version)
```

3. Für ARM64 `linux-arm64` verwenden. Das [Download-Skript](../images/linux/fetch-actions-runner.sh) prüft die festgelegte SHA-256-Summe. Die beiden Versionsausgaben und die Architektur getrennt in das Manifest eintragen. Die [systemd-Unit](../examples/runrs-runr-guest.service) nach `/etc/systemd/system/` kopieren, den DNS-Namen anpassen und mit `systemctl enable runrs-runr-guest.service` für den nächsten Start aktivieren. [LoadCredential](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html) stellt die öffentliche SMBIOS-UUID für den unprivilegierten Dienst bereit. Die Unit umfasst Agent und Runner samt Kindprozessen.
4. Vor dem Versiegeln SSH-Hostschlüssel, Maschinenidentität und Cloud-Init-Zustand entsprechend dem Basisabbild zurücksetzen. Der Runner muss unkonfiguriert sein. Keine Registrierung, Arbeitsdaten, privaten Schlüssel, GitHub- oder Proxmox-Zugangsdaten ins Template übernehmen. VM herunterfahren, in ein Template umwandeln und erst dann eine neue Vorschau freigeben. Änderungen an der freigegebenen Vorlage erfordern einen neuen Plan.

## Controller und Routing

In der [GitHub-Konfiguration](../examples/github.json) eine einzige Installation und das private Pilot-Repository einstellen. Der App die im [GitHub-Pilot](../README.md) beschriebenen Rechte für die Jobbeobachtung und JIT-Registrierung geben. Eine Runner-Gruppe mit exakt den freigegebenen privaten Repositories und deaktiviertem Zugriff für öffentliche Repositories konfigurieren. Ein eigenes Profil wie `"native-linux": "rr-native-linux"` wählen und das Label keinem anderen Pool geben. Der CLI-Pilot verwendet den REST-Abgleich. Ein Webhook-Listener wird dabei nicht gestartet.

In der Proxmox-JSON zusätzlich zu `Bootstrap` aus [Schritt 6](proxmox-pruefung.md) den folgenden Abschnitt aufnehmen. Die Datei enthält lokale Betreiberentscheidungen. Die Planfreigabe bindet die VM-Konfiguration. Der explizite Aufruf von `-proxmox-run` aktiviert die lokal konfigurierte GitHub-Zuordnung. Die Dateien vor Änderungen durch andere Benutzer schützen. `GitHubConfig` wird relativ zur Proxmox-JSON aufgelöst. Die Versionswerte sind Beispiele.

```json
{
  "Native": {
    "GitHubConfig": "github.json",
    "InstallationID": 1001,
    "Profile": "native-linux",
    "Budget": {
      "parallel": 1,
      "cpus": 2,
      "memory_bytes": 2147483648,
      "min_free_bytes": 5368709120
    },
    "Manifest": {
      "OS": "linux",
      "Arch": "amd64",
      "AgentVersion": "devel",
      "RunnerVersion": "2.339.1",
      "RunnerDir": "/opt/runrs-runr/runner"
    }
  }
}
```

## Ein Job pro Klon

1. Eine frische VM gemäß Pilotanleitung klonen, konfigurieren, bei Bedarf vergrößern und starten. Für den nativen Versuch direkt `-native-guest` und `-proxmox-run` verwenden. Der separate Test `-proxmox-identify` verbraucht bereits die einmalige Anmeldung. In diesem Fall einen neuen Klon verwenden.
2. Dem Pilot-Token vorübergehend `VM.GuestAgent.FileRead` ausschließlich an der Ziel-VM geben. Den folgenden Befehl ausführen, sobald der Gast seine Identität veröffentlicht hat. Nach der Meldung `native guest bound` das Leserecht sofort entziehen, auch bei Fehlern. Es ist für den Job nicht erforderlich. Sobald der Controller `guest file access removed` meldet, den privaten Testjob auslösen. Vor Registrierung und Übergabe prüft er die Rechte erneut. `VM.Audit` muss bestehen bleiben.

```sh
runrs-runr-controller -data "$data" -proxmox-run "$config" -approve-plan "$approval"
```

3. Den Test mit einem manuell ausgelösten Workflow ohne Repository-Token-Rechte durchführen. Den Gruppennamen anpassen. Für die Abnahme den gleichen Test zweimal mit jeweils neuer Instanz-ID, VM und Gastidentität ausführen.

```yaml
name: Native guest isolation
on: workflow_dispatch
permissions: {}
jobs:
  probe:
    runs-on:
      group: private-pilot
      labels: rr-native-linux
    steps:
      - run: |
          test ! -e "$HOME/previous-job"
          touch "$HOME/previous-job"
          id
```

Der Gast versucht vier Minuten lang die Verbindung aufzubauen. Der Controller wartet bis zu 45 Sekunden auf den TLS-Handshake. Die Einmalbindung gilt höchstens fünf Minuten für die Übermittlung. Danach kann nur der bereits gestartete Auftrag über dieselbe Verbindung weiterlaufen. Die Sitzung endet spätestens nach sechs Stunden. Der Agent startet `Runner.Listener run` mit der JIT-Konfiguration im Prozessumfeld. Der Controller erfasst Zustandswechsel, Kennungen und numerische Exitcodes. Mit dem aktualisierten Agenten kommen [gefilterte Fehlerkategorien](vm-pools-web.md#runner-diagnose-und-aufbewahrung) hinzu. Rohe Runner-Ausgaben und Dateien aus `_diag` bleiben im Gast.

Der Controller setzt `Consumed` dauerhaft vor der Übergabe. Ein Abbruch oder eine verlorene Antwort erlaubt keine Wiederholung. Der Exitcode beschreibt den Runner-Prozess. Das Ergebnis des Workflows separat in GitHub prüfen. Beide Instanz-IDs, UUIDs, Fingerabdrücke, Runner- und Job-IDs für die Abnahme vergleichen.

## Abbruch und Entsorgung

Bei einem Abbruch per SIGINT oder Verbindungsverlust beendet der Gast die Runner-Prozessgruppe. Der Zustand der VM muss extern überprüft werden. Nach jedem Versuch die VM mit dem genehmigten Plan anhalten und anschließend entsorgen. Offene Proxmox-Tasks mit `-proxmox-status` weiterverfolgen. Ein harter Stopp erfordert den separaten ausdrücklichen Befehl aus der Pilotanleitung.

```sh
runrs-runr-controller -data "$data" -proxmox-stop "$config" -approve-plan "$approval"
runrs-runr-controller -data "$data" -proxmox-reconcile "$config" -approve-plan "$approval"
runrs-runr-controller -data "$data" -proxmox-delete "$config" -approve-plan "$approval"
```

Der Abgleich nach bestätigtem Stopp prüft eine unklare GitHub-Antwort anhand des exakten Reservierungsnamens. Bei unklarem Ergebnis nach 75 Sekunden erneut abgleichen. Solange GitHub den Runner als beschäftigt meldet, bleibt die Reservierung offen. Die VM kann bei offener Reservierung nicht über den Pilotbefehl gelöscht werden. Keinen weiteren Klon mit derselben Instanz-ID anlegen.
