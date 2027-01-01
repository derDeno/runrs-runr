# Proxmox-Pools in der Weboberfläche

Im Managed Controller (`-managed`) als Administrator **Einstellungen → Infrastruktur** öffnen. Jede Verbindung verwendet eine feste Vorlage. Bestehende Pools bleiben im manuellen Modus. Die automatische Skalierung muss pro Pool ausdrücklich aktiviert werden. In beiden Modi erhält jede VM höchstens eine JIT-Konfiguration.

## Voraussetzungen

- Unter **Netzwerk** die HTTPS-Adresse für Agenten einrichten. Unter **Vorlagen** die öffentliche Gast-CA herunterladen. Das [Linux-Template](nativer-linux-pilot.md#linux-template) mit dieser CA und dem [Gastdienst](../examples/runrs-runr-guest.service) vorbereiten. Im Dienst den Agenten-Hostnamen mit Port 9443 verwenden. Der Controller öffnet während der Gastsitzung einen Listener auf allen Schnittstellen. TCP 9443 per Firewall auf das isolierte Gastnetz beschränken.
- Eine GitHub-App mit einer Installation, ausgewählten privaten Repositorys und einer isolierten Runner-Gruppe einrichten. Für den Parallelbetrieb den aktuellen Linux-Agenten im Template installieren. Er kündigt beim TLS-Verbindungsaufbau den Fingerabdruck seines temporären Schlüssels an. Der Controller prüft anschließend den Besitz dieses Schlüssels und die UUID gegen die Daten aus dem QEMU Guest Agent.
- Vor Änderungen an Verbindung oder Pool das globale Scheduling pausieren und laufende Zuweisungen abschließen lassen. Eine bestehende VM zuerst kontrolliert entsorgen.

## Konfigurieren

1. Unter **Anbieter** den Proxmox-Endpunkt, Token-ID und Token sowie den TLS-Vertrauensanker angeben. Clusterkennung, Version, Node, Storage, Ressourcenpool, Bridge, VLAN, Vorlagen-ID, erste freie Ziel-VMID, optional die letzte erlaubte VMID und die Disk-Obergrenze festlegen. Architektur und Versionen von Agent und Runner müssen zum Gast passen. Die [Proxmox-Prüfungen](proxmox-pruefung.md) beschreiben die benötigten Rechte.
2. Speichern und die Verbindung prüfen. Unter **Vorlagen** Rechte, Größe und Digest kontrollieren und die Vorlage freigeben. Änderungen an der Verbindung erfordern eine erneute Prüfung und Freigabe.
3. Unter **Runner-Pools** den Anbieter, die Installation und die Runner-Gruppe wählen. Ein eindeutiges Label mit Präfix `rr-` vergeben. vCPUs, RAM, Disk und Klonfrist einstellen. Der Pilot übernimmt das Netzwerk vom Anbieter. Im manuellen Modus gelten `minReady=0`, `maxInstances=1` und `maxCreating=1`. Die Disk darf nur wachsen.
4. Die Vorschau speichert eine inaktive Revision. Ressourcen und Routing kontrollieren. Aktivieren prüft die GitHub-Gruppe und bei einer neuen Instanz erneut den Proxmox-Plan. Bei einem Konflikt die Seite neu laden und die aktuellen Werte vergleichen.

## Temporären Gastzugriff automatisieren

Unter **Anbieter → Bearbeiten → Automatischer Gastdateizugriff** lässt sich für den Managed Controller ein zweites API-Token hinterlegen. Ohne dieses Token bleibt die bisherige manuelle Rechtevergabe erhalten. Die CLI verwendet weiterhin das manuelle Verfahren.

### Einmalig in Proxmox einrichten

1. Eine eigene Rolle `RunrsGuestRead` mit **ausschließlich** `VM.GuestAgent.FileRead` anlegen. Diese Rolle und ihre Einträge für das Betriebs-Token dem Controller vorbehalten. Keine parallelen Änderungen an diesen Einträgen vornehmen.
2. Für den normalen VM-Betrieb ein Token mit getrennter Rechtevergabe (Privilege Separation) verwenden. Der zugehörige Benutzer muss das Leserecht auf den vorgesehenen VM-Pfaden besitzen. Das Token selbst benötigt dauerhaft `VM.Audit` und die regulären VM-Rechte. Es darf im Ruhezustand weder Datei-Lese- noch Schreibzugriff oder uneingeschränkten Gastzugriff haben. Die effektiven Token-Rechte ergeben sich aus der Schnittmenge der Benutzer- und Token-Rechte. [Proxmox-Benutzerverwaltung](https://github.com/proxmox/pve-docs/blob/master/pveum.adoc#api-tokens)
3. Ein separates ACL-Token mit `Permissions.Modify` auf den einzelnen freigegebenen Pfaden wie `/vms/301` und `/vms/302` einrichten. Das ist ein weitreichendes Verwaltungsrecht. Den Geltungsbereich auf die vorgesehenen VMIDs beschränken und das Token ausschließlich auf dem Controller hinterlegen. Die API unterstützt gezielte, nicht vererbte Einträge für einzelne API-Tokens. [Proxmox-ACL-API](https://github.com/proxmox/pve-access-control/blob/master/src/PVE/API2/ACL.pm)
4. ACL-Token-ID und Geheimnis in der Anbieter-Konfiguration speichern. Verbindung prüfen, Vorlage erneut freigeben, Poolvorschau aktualisieren und den Pool aktivieren. Die Verbindungsprüfung kontrolliert die Rolle. Die Berechtigungen auf der konkreten VM prüft der Controller bei der Gastidentifikation. Für den ersten Durchlauf eine isolierte Test-VM verwenden.

### Ablauf und Fehlerbehandlung

Vor und nach dem TLS-Verbindungsaufbau liest der Controller die öffentliche Gastidentität. Für jeden Lesevorgang prüft er die VM-Bindung und schreibt vor der Rechteänderung einen Rücknahmeauftrag in `pilot.db`. Er vergibt die Rolle ohne Vererbung nur an das Betriebs-Token und entfernt sie unmittelbar nach dem Lesen. Das Proxmox-Recht erlaubt technisch das Lesen anderer Gastdateien. Der Controller ruft ausschließlich `/run/runrs-runr/identity.json` ab.

Bei einer Störung kann der Entzug ausstehen. Das Recht hat keinen vom Controller unabhängigen Ablaufzeitpunkt. Unter **Instanzen** zeigt eine Warnung den offenen Auftrag. Die VM erhält keine JIT-Konfiguration und bleibt für Änderungen gesperrt. Der Controller prüft offene Einträge auch nach einem Neustart, bei globaler Pause und bei gesperrtem Anbieter. Nach unklarer Antwort und zunächst fehlendem Eintrag wartet er mindestens 75 Sekunden ab Vergabebeginn auf eine erneute Bestätigung. Eine Wiederherstellungssperre verhindert externe Schreibzugriffe bis zur Freigabe.

Bei anhaltender Warnung die Erreichbarkeit, beide Token, die Rolle und den ACL-Eintrag am konkreten VM-Pfad prüfen. Falls der Controller ausgefallen ist, den temporären Eintrag in Proxmox entfernen und die effektiven Token-Rechte kontrollieren. Den Journalstand erhalten. Bei einem geänderten oder vererbten Eintrag ist ein manueller Abgleich nötig.

## Automatisch skalieren

1. Einen zusammenhängenden VMID-Bereich mit bis zu 16 IDs je Verbindung freihalten. Die Vorlage muss außerhalb liegen. Unter **Runner-Pools** die automatische Skalierung einschalten. Das Instanzlimit gilt unabhängig von der Größe des Bereichs. Bei 301 bis 303 und einem Maximum von zwei kann der Controller bei belegter 301 die IDs 302 und 303 nutzen. Alle Verbindungen zum selben Cluster müssen dieselbe Clusterkennung verwenden.
2. Parallele Bereitstellungen, vorbereitete Reserve und Leerlauffrist (30 bis 86400 Sekunden) festlegen. Der Controller hält die Reserve als fertig konfigurierte, ausgeschaltete Vollklone vor. Damit beginnt die kurzlebige Gastanmeldung erst bei Bedarf. Ausreichend CPU, RAM, IPs und Storage für den angezeigten Maximalbedarf aller Pools einplanen. Die Disk-Prüfung einer Klonserie ersetzt keine clusterweite Reservierung gegenüber anderen Pools und externen Clients.
3. Vorschau prüfen und Aktivierung bestätigen. Die Bestätigung erlaubt dem Controller, innerhalb der Grenzen selbstständig Vollklone zu erzeugen, zu starten, einmalig zu registrieren und dauerhaft zu löschen. Sobald das globale Scheduling läuft, kann bereits die Reserve echte VMs anlegen.
4. Unter **Instanzen** den Fortschritt je VM verfolgen. Für unbeaufsichtigten Betrieb den automatischen Gastdateizugriff einrichten. Ohne ACL-Token das temporäre Leserecht wie unten beschrieben manuell vergeben und entziehen. Der Gast versucht vier Minuten lang, den gemeinsamen TLS-Port 9443 zu erreichen.
5. **Pause** sperrt neue Starts. **Leerlaufen** lässt laufende Zuweisungen enden und entfernt ungenutzte VMs einschließlich der Reserve. Beim normalen Betrieb werden verbrauchte VMs nach abgeschlossener Zuweisung heruntergefahren und nach bestätigtem Stopp gelöscht. Überschüssige VMs werden nach Ablauf der Leerlauffrist entfernt. Ein erzwungener Stopp bleibt eine manuelle Entscheidung.

Der Regler prüft alle fünf Sekunden die Warteschlange und berücksichtigt offene Reservierungen. Jede Zuteilung erhält eine neue Instanz-ID. Freie VMIDs werden gegen Proxmox geprüft und vor dem Klonauftrag im Journal beansprucht. Offene und quarantänisierte Instanzen belegen weiterhin Plätze. Bei verlorener Verbindung oder einem Controller-Neustart laufende Registrierungen prüfen. Eine verbrauchte VM erhält keine zweite JIT-Konfiguration. Bei ungeklärtem Zustand den Pool pausieren, Proxmox und GitHub abgleichen und die betroffene Instanz kontrolliert bereinigen.

## Manuell betreiben

1. Scheduling fortsetzen. Den Vollklon getrennt bestätigen. Erst jetzt werden Ressourcen angelegt. Unter **Instanzen** ausstehende Tasks über ihre UPID prüfen. Bei Quarantäne zuerst den tatsächlichen Zustand in Proxmox und das Vorgangsjournal abgleichen.
2. Hardware anwenden, Disk-Schritt abschließen und VM starten. Nur bei manueller Rechtevergabe nach dem Boot für die Gastidentifikation kurzzeitig `VM.GuestAgent.FileRead` auf der Ziel-VM erlauben und die Gastsitzung starten. Den Status aktualisieren. Sobald der Controller zum Entzug auffordert, das Recht entfernen. Vor der JIT-Registrierung prüft der Controller auch, dass weder Schreibzugriff noch uneingeschränkter Zugriff auf den Guest Agent bestehen.
3. Pausieren oder Leerlaufen verhindert neue Starts. Laufende Arbeit abschließen lassen. Eine Anbietersperre pausiert die zugehörigen Pools. Nach Entsperrung bleiben sie pausiert.
4. Nach Ende der Sitzung die VM herunterfahren. Offene Registrierungen auf der gestoppten VM abgleichen und bei Bedarf nach 75 Sekunden erneut prüfen. Erst danach die Löschung einschließlich Systemdisk bestätigen. Für den nächsten Durchlauf den Pool pausieren, bearbeiten und eine neue Vorschau erstellen.

## Token und Wiederherstellung

Der Controller speichert die beiden Token-Geheimnisse getrennt voneinander im Datenverzeichnis unter `provider-secrets/` mit Dateimodus `0600`. In `setup.db` steht eine Referenz. Bei einer Änderung von Adresse, Betriebs-Token-ID oder CA beide verwendeten Geheimnisse erneut eingeben. Bei einem Wechsel der ACL-Token-ID das neue ACL-Geheimnis angeben. Die Dateien separat geschützt sichern und zusammen mit dem passenden Datenstand wiederherstellen. Ohne sie kann der Controller auch eine noch vorhandene VM nicht verwalten. Nach einer Wiederherstellung vor der Freigabe von Schreibzugriffen Instanzen und offene Aufgaben abgleichen.
