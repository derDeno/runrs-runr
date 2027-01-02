# Proxmox-Pools in der Weboberfläche

Für lokale und entfernte KVM-Hosts gilt die [Anleitung für libvirt/KVM](libvirt-pilot.md#webverwaltung-und-automatische-skalierung). Beide Anbieter nutzen die gemeinsame Poolsteuerung und getrennte Infrastrukturzugänge.

Im Managed Controller (`-managed`) als Administrator **Einstellungen → Infrastruktur** öffnen. Jede Verbindung verwendet eine feste Vorlage. Bestehende Pools bleiben im manuellen Modus. Die automatische Skalierung muss pro Pool ausdrücklich aktiviert werden. In beiden Modi erhält jede VM höchstens eine JIT-Konfiguration.

Mit einem [erweiterten Manifest](template-pruefung.md) steht vor der regulären Freigabe ein Testpool ohne JIT zur Verfügung. Dafür den aktuellen Linux-Agenten und automatischen Gastdateizugriff einrichten. Die folgenden Schritte beschreiben den Ablauf mit Basismanifest.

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
2. Parallele Bereitstellungen, vorbereitete Reserve und Leerlauffrist (30 bis 86400 Sekunden) festlegen. Der Controller hält die Reserve als fertig konfigurierte, ausgeschaltete Vollklone vor. Damit beginnt die kurzlebige Gastanmeldung erst bei Bedarf. Ausreichend CPU, RAM, IPs und Storage für den angezeigten Maximalbedarf aller Pools einplanen. Unter **Ressourcenbudgets** die für den Controller verfügbare Kapazität begrenzen. Externe Proxmox-Nutzer können weiterhin Ressourcen belegen.
3. Vorschau prüfen und Aktivierung bestätigen. Die Bestätigung erlaubt dem Controller, innerhalb der Grenzen selbstständig Vollklone zu erzeugen, zu starten, einmalig zu registrieren und dauerhaft zu löschen. Sobald das globale Scheduling läuft, kann bereits die Reserve echte VMs anlegen.
4. Unter **Instanzen** den Fortschritt je VM verfolgen. Für unbeaufsichtigten Betrieb den automatischen Gastdateizugriff einrichten. Ohne ACL-Token das temporäre Leserecht wie unten beschrieben manuell vergeben und entziehen. Der Gast versucht vier Minuten lang, den gemeinsamen TLS-Port 9443 zu erreichen.
5. **Pause** sperrt neue Starts. **Leerlaufen** lässt laufende Zuweisungen enden und entfernt ungenutzte VMs einschließlich der Reserve. Beim normalen Betrieb werden verbrauchte VMs nach abgeschlossener Zuweisung heruntergefahren und nach bestätigtem Stopp gelöscht. Überschüssige VMs werden nach Ablauf der Leerlauffrist entfernt. Ein erzwungener Stopp bleibt eine manuelle Entscheidung.

Der Regler prüft alle fünf Sekunden die Warteschlange und berücksichtigt offene Reservierungen. Jede Zuteilung erhält eine neue Instanz-ID. Freie VMIDs werden gegen Proxmox geprüft und vor dem Klonauftrag im Journal beansprucht. Offene und quarantänisierte Instanzen belegen weiterhin Plätze. Bei verlorener Verbindung oder einem Controller-Neustart laufende Registrierungen prüfen. Eine verbrauchte VM erhält keine zweite JIT-Konfiguration. Bei ungeklärtem Zustand den Pool pausieren, Proxmox und GitHub abgleichen und die betroffene Instanz kontrolliert bereinigen.

## VM-Lebenszyklus und Zeitlimits

Unter **Runner-Pools → VM-Lebenszyklus und Zeitlimits** lassen sich für automatische Proxmox- und libvirt/KVM-Pools acht optionale Werte in Sekunden festlegen. Dazu den Pool leerlaufen lassen, pausieren und die neue Vorschau prüfen. Manuelle Einzel-VMs und reine Vorlagentests verwenden den bisherigen Ablauf. Leere Felder erhalten das Standardverhalten. Die Klonfrist und die Leerlauffrist für überzählige Instanzen bleiben eigenständige Einstellungen.

| Einstellung | Bereich in Sekunden | Wirkung |
|---|---|---|
| Maximale Bereitschaftsdauer | 60–2.592.000 | Beginnt nach bestätigter Vorbereitung der ausgeschalteten Reserve. Standardmäßig keine Altersgrenze. |
| Maximale VM-Lebensdauer | 60–2.592.000 | Beginnt beim protokollierten Klonauftrag. Begrenzt die Annahme neuer Arbeit. Standardmäßig keine Altersgrenze. |
| VM-Start | 10–3.600 | Zeit für die Bestätigung des Starts durch den Provider. Ohne Vorgabe gilt eine Journalfrist von 900 Sekunden. |
| Gastregistrierung | 10–3.600 | Vom bestätigten VM-Start bis zur JIT-Übergabe. Ohne Vorgabe gelten die bestehenden Verbindungs- und Identitätsfristen. |
| Jobübernahme | 10–3.600 | Ab JIT-Registrierung bis zur Prüfung auf ungenutzte Runner. Standard 120 Sekunden. Vor einem Stopp prüft der Controller die GitHub-Belegung und wartet nach dem Entfernen der Routing-Labels mindestens 75 Sekunden. |
| Joblaufzeit | 10–21.600 | Ab der ersten protokollierten GitHub-Zuweisung. Bei Fristablauf fordert der Controller den Gast zum Runner-Stopp auf, wenn der Job weiterhin als aktiv gemeldet ist. Ohne Vorgabe kein zusätzliches Joblimit. |
| Bestätigung des Runner-Abbruchs | 10–300 | Wartezeit auf die Rückmeldung des Gastagenten nach einem Stopp- oder Abbruchbefehl. Standard 15 Sekunden. |
| Stopp oder Löschung | 10–3.600 | Eigene Frist pro Provider-Vorgang. Standard 900 Sekunden im Journal. |

Die Bereitschaftsdauer darf die VM-Lebensdauer nicht überschreiten. Die früheste gültige Frist entscheidet. **Instanzen** zeigt die Annahmefrist und ihren Grund. Ein Neustart, eine neue Nachfrage oder eine Statusmeldung setzt das Alter nicht zurück. Die Identitätsbindung bleibt auf höchstens fünf Minuten begrenzt. Die bestehende Obergrenze von sechs Stunden für die gesamte Gastsitzung sowie kürzere Transportfristen bleiben wirksam.

Beispiel mit einer Reserve von zwei VMs, 3.600 Sekunden Bereitschaft und 7.200 Sekunden Lebensdauer. Eine seit einer Stunde vorbereitete VM wird auch ohne neue Jobanfrage ausgesondert. Der Regler füllt die Reserve im Rahmen der Pool- und Clusterlimits mit frischen Instanzen auf. Bei ausgelastetem Budget wartet er auf bestätigte Löschungen. Ein bereits übergebener Job läuft trotz der Altersgrenze weiter.

Die Prüfung erfolgt beim Abgleich und vor der Übergabe. Pausen, Wiederherstellungssperren, unerreichbare Anbieter und laufende Vorgänge können die Bereinigung verzögern. Bei unklarem Ausgang bleiben die Ressourcen gebucht. Fristablauf allein erlaubt weder einen erzwungenen Stopp noch das Löschen einer ungeprüften VM. Bei Quarantäne die Aufgabe und das tatsächliche Inventar abgleichen.

## Gemeinsame Ressourcen und Prioritäten

Unter **Infrastruktur → Ressourcenbudgets** die Clusterkennung auswählen und Instanzen, parallele Bereitstellungen, vCPU, RAM in MiB, Disk in GiB und IP-Adressen festlegen. Jede VM belegt eine Adresse. Das Limit umfasst alle Verbindungen mit derselben Kennung. Für bestehende Installationen ohne Budget gelten weiterhin die jeweiligen Poollimits. Ein Strich kennzeichnet ein fehlendes gemeinsames Limit.

Der Controller bucht die Ressourcen aus der genehmigten Vorschau zusammen mit dem VMID-Anspruch in einer Transaktion. Das gilt auch für manuelle Vollklone. Ausgeschaltete, ungeklärte und quarantänisierte VMs belegen ihre Ressourcen bis zur bestätigten Löschung. Ein offener Start belegt zusätzlich einen Bereitstellungsplatz. Sinkt das Budget unter die Belegung, warten neue Klone und Starts. Laufende Jobs bleiben erhalten.

Die Priorität automatischer Pools reicht von 0 bis 100. Höhere Werte erhalten zuerst Zugriff auf freie Kapazität, bei Gleichstand entscheidet der Poolname in aufsteigender Reihenfolge. Die Priorität verdrängt weder laufende VMs noch vorbereitete Reserven. Unabhängige Cluster arbeiten parallel. Bei wiederholten Fehlern wächst die Wartezeit je Pool bis auf eine Minute.

## Zentraler Cache

Unter **Einstellungen → Zentraler Cache → Playwright** die Downloadadresse und die Richtlinie je Runner-Pool festlegen. Neue Pools beginnen mit **Aus**. Vor dem Einschalten den Gastagenten im Template aktualisieren und die CA installieren. Unter **Instanzen** zeigt der Controller die Pool-Revision, den Prüfzeitpunkt und das Ergebnis. [Gastprüfung und Messung](cache-pilot.md#native-linux-gäste) beschreiben den Ablauf bei Ausfällen.

## Manuell betreiben

1. Scheduling fortsetzen. Den Vollklon getrennt bestätigen. Erst jetzt werden Ressourcen angelegt. Unter **Instanzen** ausstehende Tasks über ihre UPID prüfen. Bei Quarantäne zuerst den tatsächlichen Zustand in Proxmox und das Vorgangsjournal abgleichen.
2. Hardware anwenden, Disk-Schritt abschließen und VM starten. Nur bei manueller Rechtevergabe nach dem Boot für die Gastidentifikation kurzzeitig `VM.GuestAgent.FileRead` auf der Ziel-VM erlauben und die Gastsitzung starten. Den Status aktualisieren. Sobald der Controller zum Entzug auffordert, das Recht entfernen. Vor der JIT-Registrierung prüft der Controller auch, dass weder Schreibzugriff noch uneingeschränkter Zugriff auf den Guest Agent bestehen.
3. Pausieren oder Leerlaufen verhindert neue Starts. Laufende Arbeit abschließen lassen. Eine Anbietersperre pausiert die zugehörigen Pools. Nach Entsperrung bleiben sie pausiert.
4. Nach Ende der Sitzung die VM herunterfahren. Offene Registrierungen auf der gestoppten VM abgleichen und bei Bedarf nach 75 Sekunden erneut prüfen. Erst danach die Löschung einschließlich Systemdisk bestätigen. Für den nächsten Durchlauf den Pool pausieren, bearbeiten und eine neue Vorschau erstellen.

## Token und Wiederherstellung

Der Controller speichert die beiden Token-Geheimnisse getrennt voneinander im Datenverzeichnis unter `provider-secrets/` mit Dateimodus `0600`. In `setup.db` steht eine Referenz. Bei einer Änderung von Adresse, Betriebs-Token-ID oder CA beide verwendeten Geheimnisse erneut eingeben. Bei einem Wechsel der ACL-Token-ID das neue ACL-Geheimnis angeben. Die Dateien separat geschützt sichern und zusammen mit dem passenden Datenstand wiederherstellen. Ohne sie kann der Controller auch eine noch vorhandene VM nicht verwalten. Nach einer Wiederherstellung vor der Freigabe von Schreibzugriffen Instanzen und offene Aufgaben abgleichen.

### Normaler Neustart

Der Controller sperrt alte Gastverbindungen und prüft je Cluster zuerst die gespeicherten UPIDs, den sichtbaren Bestand, die VM-Identitäten, die Gastgenerationen und offene GitHub-Registrierungen. Ein offener Auftrag wird weiter beobachtet. Ein erneuter Schreibversuch auf Verdacht entfällt. Bei unterbrochenen Sitzungen bleibt die VM während eines laufenden oder ungeklärten Jobs erhalten. Wenn die Prüfung fehlschlägt, zeigt **Wiederanlauf** den betroffenen Pool. Neue Starts im selben Cluster warten auf die Klärung.

### Freigabe nach Backup-Restore

1. Den bisherigen Controller nachweislich stoppen. Scheduling pausiert lassen und die passenden Token-Dateien wiederherstellen.
2. Unter **Infrastruktur → Wiederanlauf** auf **Bestand prüfen** klicken. Die Prüfung liest Proxmox und GitHub und aktualisiert das lokale Journal. Sie löst keine externen VM- oder ACL-Änderungen aus.
3. Den Bericht mit Proxmox und GitHub vergleichen. Das Token sieht nur die durch ACLs freigegebenen Objekte in den konfigurierten Poolbereichen. Ein fehlender Eintrag belegt keine Löschung. Nicht erfasste VMs und mögliche Runner ohne Journaleintrag gesondert untersuchen. Sie werden weder übernommen noch gelöscht. Bei offenen Tasks erneut prüfen. Identitätskonflikte, Quarantäne oder unerreichbare Verbindungen vor der Freigabe klären.
4. **Wiederherstellung freigeben** innerhalb von fünf Minuten bestätigen. Der Controller wiederholt die Prüfung. Abweichungen im Bericht oder geänderte Konfigurations- und Richtlinienrevisionen erfordern eine neue Prüfung. Die Freigabe wird mit einem Prüfwert protokolliert. Der Entzug temporärer Gastleserechte kann jetzt wieder anlaufen.
5. Die erneute Wiederanlaufprüfung abwarten. Anschließend das Scheduling separat fortsetzen.
