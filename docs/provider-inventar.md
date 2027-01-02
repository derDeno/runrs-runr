# Provider-Inventar und Hardware

## Ein Ziel auswählen

1. Unter **Infrastruktur → Anbieter** einen Anbieter anlegen oder bearbeiten. Bei Proxmox die HTTPS-Adresse, Token-ID und gegebenenfalls das CA-Zertifikat angeben. Ein gespeichertes Token wird nur für dieselbe Adresse, Token-ID und Vertrauenskette verwendet. Das separate ACL-Token bleibt bei der Abfrage außen vor. Bei KVM den lokalen Host oder ein konfiguriertes SSH-Ziel wählen. Auf Remote-Hosts denselben Controller-Build als SSH-Helfer installieren.
2. **Anbieterinventar abrufen** liest die sichtbaren Ziele. Die Abfrage verändert keine VM, speichert keine Zugangsdaten und reserviert keine VMID. Änderungen an der Verbindung verwerfen die Auswahl. Die Abfrage hat ein Zeitlimit von 45 Sekunden und akzeptiert höchstens 512 Kombinationen. Bei einem Fehler bleiben die manuellen Felder verfügbar.
3. Bei Bedarf Vorlage, Netzwerk und Festplattenlimit vorgeben. **Automatisch auswählen** behält eine angegebene Vorlage und Bridge bei. Die Vorlage muss ins Limit passen und der freie Speicher mindestens das Limit abdecken. Unter den passenden Zielen gewinnt das mit dem meisten freien Speicher. Bei Gleichstand entscheiden der Reihe nach Node, Vorlagen-ID, Vorlagenname, Netzwerk und Speichername. Ohne Vorgaben die gewählte Vorlage und das Netzwerk besonders prüfen. Mit **Auswahl übernehmen** lässt sich ein anderes Ziel aus der Liste eintragen. Ist dessen Vorlage größer als das Limit, steigt das Eingabefeld auf die Vorlagengröße.
4. Felder kontrollieren, speichern, Anbieter prüfen und Vorlage freigeben. Die [Template-Prüfung](template-pruefung.md) und die [Vertrauensklasse](gast-vertrauen.md) gelten weiterhin. Für die [dynamische Platzierung](vm-pools-web.md#dynamische-platzierung) jedes weitere Ziel separat einrichten, prüfen und im Pool auswählen. Ohne zusätzliche Auswahl bleibt die Skalierung an ein Ziel gebunden.

### Proxmox

Das Inventar berücksichtigt gestoppte QEMU-Vorlagen auf sichtbaren Online-Nodes. Für die Quelle werden nur die VM-Rechte `VM.Audit` und `VM.Clone` akzeptiert. Vollklone bleiben auf dem Node der Vorlage. Bridge und VLAN stammen aus der einzelnen Netzwerkkarte. Die Bridge muss aktiv sein und das VLAN zulassen. Der Zielspeicher muss aktiv sein, VM-Images erlauben und Platz für die Vorlage haben.

Bei mehreren Ressourcenpools den gewünschten Pool auswählen. Die vorgeschlagene VMID füllt nur ein leeres Startfeld. Vor der Freigabe den kompletten Bereich prüfen. Die gemeldete PVE-Version mit der tatsächlich getesteten Version vergleichen. Die Vorschau prüft die Rechte für das konkrete Ziel erneut. Das Inventar ist durch Berechtigungen gefiltert und eignet sich nicht zum Nachweis einer Löschung.

### libvirt/KVM

Das Inventar kombiniert aktive Netze des gewählten Hosts mit regulären RAW-Dateien unter `templates`. Symlinks sowie für Gruppe oder andere schreibbare Dateien bleiben außen vor. Den erwarteten SHA-256-Wert aus einer unabhängigen Freigabe übernehmen. Die Auswahl liest keine Prüfsumme als Vertrauensnachweis ein. Der freie Platz bezieht sich auf das Dateisystem von `pools`.

## Erweiterte Hardware im Pool

- **vCPUs insgesamt** zählt für das Budget. Bei vier vCPUs und zwei Sockeln entstehen zwei Kerne je Sockel. Zulässig sind ein, zwei oder vier Sockel, sofern die Division aufgeht. Ohne Vorgabe verwendet Proxmox einen Sockel und libvirt seine Standardtopologie. [Proxmox QEMU-Konfiguration](https://github.com/proxmox/qemu-server/blob/master/src/PVE/QemuServer.pm)
- **Host-CPU** setzt bei Proxmox das Modell `host` nach Prüfung der [gemeldeten CPU-Modelle](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu/CPU.pm). Bei KVM muss `host-passthrough` verfügbar sein. Der Modus kann die Migration auf andere Hosts einschränken. [libvirt CPU-Modell und Topologie](https://libvirt.org/formatdomain.html#cpu-model-and-topology)
- **Speicherreserve** in GiB gilt einmal je geprüftem Klonvorgang oder gemeinsam gestarteter Gruppe. Zwei neue VMs mit je 32 GiB und 10 GiB Reserve benötigen bei der Gruppenprüfung mindestens 74 GiB freien Platz. Null deaktiviert die zusätzliche Reserve. Die Abfrage misst verfügbaren Platz zum Prüfzeitpunkt. Andere Pools, externe Schreibvorgänge und späteres Wachstum dünn belegter Images können ihn anschließend verbrauchen.
- **Firewall-Option der Netzwerkkarte** verlangt bei Proxmox `firewall=1` an Vorlage und Klon. Der Controller ändert keine Firewall-Regeln. Die Wirksamkeit der Regeln auf Cluster, Node und VM separat prüfen.

Änderungen an diesen Einstellungen benötigen eine neue Pool-Vorschau. Bestehende Konfigurationen ohne die zusätzlichen Felder behalten ihre bisherigen Standardwerte.
