# Proxmox-Pools in der Weboberfläche

Für lokale und entfernte KVM-Hosts gilt die [Anleitung für libvirt/KVM](libvirt-pilot.md#webverwaltung-und-automatische-skalierung). Beide Anbieter nutzen die gemeinsame Poolsteuerung und getrennte Infrastrukturzugänge.

Im Managed Controller (`-managed`) als Administrator **Einstellungen → Infrastruktur** öffnen. Jede Verbindung verwendet eine feste Vorlage. Bestehende Pools bleiben im manuellen Modus. Die automatische Skalierung muss pro Pool ausdrücklich aktiviert werden. In beiden Modi erhält jede VM höchstens eine JIT-Konfiguration.

Mit einem [erweiterten Manifest](template-pruefung.md) steht vor der regulären Freigabe ein Testpool ohne JIT zur Verfügung. Dafür den aktuellen Linux-Agenten und automatischen Gastdateizugriff einrichten. Die folgenden Schritte beschreiben den Ablauf mit Basismanifest.

## Voraussetzungen

- Unter **Netzwerk** die HTTPS-Adresse für Agenten einrichten. Unter **Vorlagen** die öffentliche Gast-CA herunterladen. Das [Linux-Template](nativer-linux-pilot.md#linux-template) mit dieser CA und dem [Gastdienst](../examples/runrs-runr-guest.service) vorbereiten. Im Dienst den Agenten-Hostnamen mit Port 9443 verwenden. Der Controller öffnet während der Gastsitzung einen Listener auf allen Schnittstellen. TCP 9443 per Firewall auf das isolierte Gastnetz beschränken.
- Eine GitHub-App mit einer Installation, ausgewählten privaten Repositorys und einer isolierten Runner-Gruppe einrichten. Für den Parallelbetrieb den aktuellen Linux-Agenten im Template installieren. Er kündigt beim TLS-Verbindungsaufbau den Fingerabdruck seines temporären Schlüssels an. Der Controller prüft anschließend den Besitz dieses Schlüssels und die UUID gegen die Daten aus dem QEMU Guest Agent.
- Vor Änderungen an Verbindung oder Pool das globale Scheduling pausieren und laufende Zuweisungen abschließen lassen. Eine bestehende VM zuerst kontrolliert entsorgen.

## Konfigurieren

Vor dem Speichern des ersten Proxmox-Anbieters den [Provider-Schlüssel einrichten](geheimnisse-und-backups.md).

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

## Dynamische Platzierung

Unter **Runner-Pools** die automatische Skalierung einschalten und bei **Dynamische Platzierung** bis zu sieben weitere Anbieter auswählen. Jeder Anbieter steht für ein bestimmtes Ziel. Die Auswahl ist optional. Manuelle Pools und Testklone verwenden immer ein einzelnes Ziel.

- Für alle Ziele müssen Anbietertyp, Architektur, Agent- und Runner-Version, Bridge, VLAN und Manifest übereinstimmen. Jedes Abbild separat prüfen und freigeben. Unterschiedliche Abbilder sind möglich. Vor der Aktivierung sicherstellen, dass sie für dieselben Jobs geeignet sind und die Netzwerke auf allen Hosts dieselbe Isolation bieten.
- Bei Proxmox pro Cluster unterschiedliche Kombinationen aus Node und Storage verwenden. VMID-Bereiche dürfen sich innerhalb eines Clusters nicht überschneiden. Für jeden Bereich die benötigten Rechte einrichten. Die Bereiche zählen zusammen, mit höchstens 16 Instanzen je Pool. Bei KVM pro Host ein Ziel verwenden.
- Die Vorschau prüft jedes Ziel mit der gemeinsamen Hardwarekonfiguration. Vor Änderungen am Zielsatz den Pool leeren und anschließend eine neue Vorschau erstellen.

Für jeden neuen Klon bevorzugt der Controller unter den zulässigen Zielen Nodes mit frischen Messwerten und der niedrigsten erwarteten Auslastung. Bei Gleichstand oder fehlenden Messwerten zählt zuerst die Anzahl noch nicht gelöschter VMs auf dem Node, dann die Belegung des einzelnen Ziels und zuletzt die Reihenfolge der Auswahl. Clusterbudgets, Speicherprüfungen und Poolgrenzen gelten weiterhin.

Ein erschöpftes Budget, fehlender Speicherplatz, belegte VMIDs oder ein Fehler bei der Klonvorprüfung können zur Wahl eines anderen freigegebenen Ziels führen. Nach einem Schreibversuch bleibt die Buchung auch bei Antwortverlust dem ursprünglichen Ziel zugeordnet. Bestehende VMs werden nicht verschoben. Bei unklarer Zuordnung oder ungeklärtem Bestand kann der Controller den Wiederanlauf oder den Abgleich sperren. In diesem Fall die Instanzen und das Inventar auf den betroffenen Zielen prüfen.

## Node-Auslastung und Wartung

Unter **Infrastruktur → Nodes** zeigt der Controller Messzeit, CPU-Auslastung, verfügbaren RAM, gebuchte Ressourcen und aktive Zuweisungen. Er fragt geprüfte, entsperrte Verbindungen alle zehn Sekunden ab. Proxmox liefert die Werte über `/nodes`. KVM verwendet zwei Messungen aus `/proc/stat` und `MemAvailable` aus `/proc/meminfo`. Bei Remote-KVM muss der SSH-Helfer auf dem Ziel die Aktion `load` unterstützen. Vor dem Aktivieren der Messpflicht ältere Helfer aktualisieren und die Messzeit prüfen.

Für die Platzierung zählt bei der CPU der höhere Wert aus gemessener Last und dem Anteil gebuchter und geplanter vCPUs. Zum belegten RAM kommen noch nicht laufende VMs, Starts seit der Messung und geplante Klone hinzu. Der höhere der beiden Auslastungsgrade geht voll in die Bewertung ein, der niedrigere zu einem Viertel. Das ist eine Schätzung. Externe Last kann sich zwischen zwei Messungen ändern.

Die Grenzen gelten für alle verwalteten Nodes. Ab der eingestellten CPU-Schwelle oder bei zu wenig verfügbarem RAM für die VM und die Reserve warten neue Klone und Starts. Voreingestellt sind 100 Prozent und 0 MiB Reserve. Ab 30 Sekunden gelten Werte als veraltet. Ohne frische Messwerte arbeitet der Controller standardmäßig anhand der Buchungen weiter. Wer die Lastgrenzen auch bei Messausfällen durchsetzen möchte, aktiviert die Pflicht zu frischen Messwerten. Dann warten neue Klone und Starts auf diesem Node, bis wieder Messwerte eintreffen.

1. **Wartung starten** sperrt neue Klone, Starts und Gastregistrierungen über alle Pools desselben Nodes. Bei Proxmox zählen Clusterkennung und Node, bei KVM die Hostkennung. Die Sperre übersteht einen Neustart.
2. Zugewiesene Jobs dürfen abschließen. Der automatische Abgleich entfernt ungenutzte automatische VMs dauerhaft und kann Ersatz auf freigegebenen Zielen anlegen, soweit die Budgets reichen. Es findet keine Live-Migration statt.
3. Vor dem Abschalten Zuweisungen und Instanzen kontrollieren. Pausen, Restore-Sperren, unerreichbare Hosts, manuelle VMs und ungeklärte oder quarantänisierte Instanzen können eine vollständige Leerung verhindern. Der Modus steuert nur den Controller und schaltet den Host selbst nicht ab.
4. Nach der Wartung Erreichbarkeit und Messwerte prüfen und **Wartung beenden** wählen.

## Schrittweise Aktualisierung

Ein aktiver automatischer Proxmox- oder KVM-Pool kann neue Hardwarewerte, Zeitlimits, Priorität, Reserve, Instanzgrenzen und eine neue Vorlage erhalten. Manuelle Pools und Testläufe bleiben beim bisherigen Verfahren. Ein Wechsel von Installation, Runner-Gruppe, Label, Vertrauensklasse, Netzwerk oder Zielstandorten erfordert weiterhin einen geleerten Pool.

1. Unter **Runner-Pools** beim aktiven Pool **Schrittweise Aktualisierung planen** wählen. Änderungen eintragen, bei privilegierten Gästen die angezeigten Repositories prüfen und die Vorschau speichern. Bis zur Freigabe arbeitet der Pool mit den bisherigen Werten weiter.
2. Anbieterrevision, Vorlagenkennung, Ressourcen und maximale Belegung kontrollieren. Für eine bereits freigegebene Vorlage **Schrittweise Aktualisierung starten** bestätigen. **Aktualisierung verwerfen** löscht die Vorschau samt vorgemerktem Wechsel. Bis dahin sind die betroffenen Anbieter gegen Bearbeitung gesperrt.
3. Bei laufender Aktualisierung zeigt die Poolansicht die verbliebenen VMs der alten Revision. Unter **Instanzen** lassen sich die ursprüngliche Poolrevision und der Anbieter jeder VM prüfen. **Pausieren** unterbricht den Austausch. Nach erneuter Aktivierung setzt der Controller ihn fort. Bei einer noch unbestätigten Vorschau verwirft das Pausieren die Planung.

### Automatischer Wechsel bei Vorlagenfreigabe

Die bisherige Vorlage bis zur Entsorgung der letzten alten VM unverändert verfügbar lassen. Für das neue Abbild einen **separaten Anbieter** am gleichen Standort einrichten und prüfen. Beide Verbindungen müssen dieselbe Architektur und Netzwerkzuordnung haben. Bei Proxmox bleiben Endpunkt, TLS-Vertrauen, Token-ID, Ressourcenpool und Storage gleich. Als VMID-Bereich den bisherigen oder einen vollständig getrennten Bereich verwenden. Für neue Vorlagen mit Manifest einen getrennten Bereich vorsehen. Nach dem erfolgreichen Test und der bestätigten Entsorgung den Testpool pausieren. Der Betriebspool kann dann den Bereich desselben Anbieters übernehmen. Bis zur letzten alten VM bleiben auch die bisherigen IDs für den Pool reserviert. Bei KVM bleiben Host und Verzeichnis des Pools gleich. Die Vorlage kann eine andere ID bzw. einen anderen RAW-Dateinamen haben. Bei dynamischer Platzierung bleibt die Liste der zusätzlichen Ziele im Dialog erhalten. Alle Ziele müssen die Kompatibilitätsprüfung bestehen.

Den geprüften Anbieter in der Aktualisierungsvorschau auswählen. **Bei Vorlagenfreigabe aktualisieren** autorisiert einmalig den Wechsel zu dieser konkreten Anbieterrevision mit dem angezeigten Digest. Unter **Vorlagen** stehen die betroffenen Pools vor der Freigabe. Bei Manifesten bleibt ein erfolgreicher Vorlagentest mit bestätigter Entsorgung erforderlich. Die Freigabe prüft die vorgemerkten Pools erneut und speichert Freigabe und Wechsel gemeinsam. Schlägt eine Prüfung fehl, bleibt der bisherige Stand bestehen. Eine spätere Änderung des Anbieters benötigt eine neue Vorschau.

### Ablauf und Rückweg

Neue Klone verwenden nach dem Wechsel die neue Revision. Alte Gäste erhalten keine neuen Jobs. Laufende Zuweisungen behalten ihre bisherigen Fristen. Die Bereinigung erfolgt mit der ursprünglichen Zielbindung und dem zugehörigen Klonplan. Auch unklare VMs zählen bis zur bestätigten Löschung gegen die gemeinsamen Grenzen. Die Proxmox-Vorschau darf bei einer bereits gebuchten ersten VMID die geplanten Werte prüfen. Jeder tatsächliche Klon erfordert eine freie VMID.

Pro Durchlauf gibt der Controller höchstens eine unbenutzte alte Reserve zum Austausch frei. Bei Bedarf wartet er vor dem nächsten Austausch auf die neue Kapazität. Die Reserve kann vorübergehend kleiner werden, insbesondere bei nur einem Platz. Ist ein neues Limit kleiner als die aktuelle Belegung, bleiben laufende Jobs erhalten. Die Fortschrittsanzeige zählt alte VMs bis zur Löschung. Die reguläre Skalierung füllt die Reserve nach Bedarf auf.

Bei einem Problem den Pool pausieren und offene Vorgänge, Quarantäne und Anbieter unter **Wiederanlauf** prüfen. Eine begonnene Aktualisierung kann nicht durch eine zweite überlagert werden. Für den Rückweg nach Abschluss die bisherige freigegebene Vorlage erneut auswählen und bestätigen. Alternativ den Pool kontrolliert leerlaufen lassen und im leeren Zustand neu konfigurieren.

## Überwachung und Betriebsmetriken

Unter **Einstellungen → Infrastruktur → Überwachung** stehen die letzte Stunde, die letzten 24 Stunden (Standard) und die letzten sieben Tage zur Wahl. Über **Bereich** zwischen allen Pools, einem Pool und einem Anbieter wechseln. Die Ansicht zeigt die beim Klon gespeicherte Poolrevision über ihre damalige Anbieterzuordnung an. Messungen bleiben damit auch nach einem Wechsel dem ursprünglichen Anbieter zugeordnet. Die Auswertung reicht über die 200 Einträge der Instanzliste hinaus.

**Aktueller Zustand** gilt unabhängig vom Zeitraum. Auch ausgeschaltete Reserven und VMs in Quarantäne belegen bis zur bestätigten Löschung Kapazität. Die Werte stammen aus dem genehmigten Klonplan und beschreiben reservierte Ressourcen. Bei unvollständigen Daten erscheint ein Hinweis. Über die Kennung des ältesten offenen Vorgangs lässt sich die betroffene VM unter **Instanzen** finden.

**Laufzeiten** zählen eine Messung, wenn ihr Ende im gewählten Zeitraum liegt. Die Tabelle zeigt Anzahl, Mittelwert, P95 und Maximum. P95 ist der aufgerundete 95-Prozent-Rang in der aufsteigend sortierten Messreihe. Bei weniger als 20 Werten entspricht das dem Maximum. Unvollständige oder zeitlich widersprüchliche Messungen entfallen. Ein Strich steht für einen fehlenden Wert oder eine deaktivierte Schwelle.

| Messung | Beginn und Ende | Erste Warnschwelle für P95 |
|---|---|---|
| Wartezeit | Erstellung bis Start des von GitHub tatsächlich zugewiesenen Jobs | 300 s |
| Klon | Klonauftrag bis bestätigter Klon | 600 s |
| Boot | Startauftrag bis zur ersten authentifizierten Gastbindung im Webbetrieb | 180 s |
| JIT | Anforderung bis protokollierter Registrierung | 30 s |
| Job | Von GitHub gemeldeter Start bis Abschluss | 3.600 s |
| VM-Bereinigung | Erster Stoppauftrag bis bestätigter Löschung, bei ungestarteten VMs ab Löschauftrag | 300 s |

Die neuen Zeitstempel für Gastbindung und GitHub-Jobs werden ab dem Update erfasst. Alte Daten werden nur ausgewertet, soweit Zeitstempel vorliegen. Vorlagentests ohne JIT können etwa Klon- und Bootzeiten liefern. Sie erzeugen keine Jobmessung.

Unter **Warnschwellen** gelten die Werte für alle Auswertungen. Bei Überschreitung der Laufzeitschwelle oder einer offenen Vorgangsdauer von anfangs 600 Sekunden erscheint eine Warnung. Ab zunächst drei Fehlern im Zeitraum warnt die Ansicht vor wiederholten Fehlern. Gezählt werden fehlgeschlagene oder unter Quarantäne gestellte Anbietervorgänge, fehlgeschlagene Gastprüfungen und GitHub-Jobs mit den Ergebnissen `failure`, `timed_out`, `startup_failure` oder `action_required`. Ein abgebrochener Job zählt nicht als Fehler. Die Liste zeigt bis zu zehn aktuelle Einträge, jeweils den letzten Fehler pro VM und Kategorie, mit den verfügbaren Kennungen für Anbieter, Pool, VM, Reservierung und Job.

Null deaktiviert eine einzelne Schwelle. Ungeklärte VMs und Quarantäne bleiben immer sichtbar. Die Schwellen steuern ausschließlich Hinweise in der Weboberfläche. Sie verändern weder Zeitlimits noch die Skalierung und versenden keine Nachrichten. Die Startwerte nach den ersten Pilotmessungen überprüfen.

**Jede Minute aktualisieren** ruft bei sichtbarer Seite den aktuellen Stand ab. Während der Bearbeitung der Warnschwellen pausiert die Abfrage. Bei einem fehlgeschlagenen Abruf bleibt der bisherige Stand mit Warnhinweis erhalten. Die Auswertung liest lokale Datenbanken und startet keine Provider- oder GitHub-Abfrage.

## Runner-Diagnose und Aufbewahrung

Unter **Einstellungen → Infrastruktur → Runner-Diagnose** stehen die letzten Runner-Zuweisungen mit Startanforderung, erster Laufmeldung, gegebenenfalls Stoppanforderung und Abschluss. Über **Instanzen** und die Fehlerliste der **Überwachung** lässt sich eine Zuweisung direkt öffnen. Die Suche vergleicht den vollständigen Poolnamen, die interne VM-Kennung, die externe VMID oder UUID, die Zuweisungs-ID oder die numerische GitHub-Job-ID. Die Liste zeigt jeweils 50 Einträge. Bei wiederverwendeten VMIDs zusätzlich die interne Kennung, Generation und Poolrevision beachten.

### Welche Daten verlassen den Gast?

Controller und Linux-Agent handeln innerhalb der authentifizierten TLS-Verbindung das Gastprotokoll aus. Für die Fehlerkategorien zuerst den Controller aktualisieren und anschließend den Agenten im Template aktualisieren, neu prüfen und freigeben. Bei beiderseitiger Unterstützung wird `runrs-guest/2` verwendet. Mit älteren Gegenstellen bleibt `runrs-guest/1` verfügbar. Der aktualisierte Controller kann dann den zeitlichen Ablauf und den Exitcode erfassen. Für frühere Läufe lassen sich fehlende Kategorien nicht nachträglich ermitteln.

Der Agent merkt sich vor dem Runner-Start vorhandene Dateinamen. Er prüft während der Ausführung höchstens alle 30 Sekunden und beim Prozessende neue `Runner_*.log` und `Worker_*.log` in `_diag`. Die Prüfung verwendet unter Linux `openat2` und überspringt symbolische Links, Mountwechsel, mehrfach verlinkte Dateien und Spezialdateien. Bei mehr als 64 Verzeichniseinträgen entfällt die Auswertung. Pro Prüfung werden bis zu acht Dateien mit jeweils den letzten 128 KiB berücksichtigt. Eine eingeschränkte Prüfung wird angezeigt, etwa wenn der Kernel den Dateizugriff nicht unterstützt.

Aus erkannten ERR-Zeilen sendet der Agent ausschließlich feste Kategorien. Dateinamen, Freitext, URLs, Umgebungsvariablen und die Logdateien selbst werden durch die Diagnosefunktion nicht übertragen. Der Controller ordnet die Kategorien der gebundenen VM-Generation und der gestarteten Zuweisung zu. Er verwendet eigene Zeitstempel und speichert Änderungen vor dem Abschluss der Sitzung in `pilot.db`. Ein Fehler beim Speichern wird protokolliert und verhindert den Runner-Stopp nicht.

### Fehler einordnen

- Bei fehlgeschlagenem Start die Datei `bin/Runner.Listener` und ihre Ausführungsrechte im Template prüfen. Bei Platz- oder Speichermangel die Poolressourcen und den Bericht der Gastprüfung vergleichen.
- Bei DNS-, TLS-, Verbindungs- oder Zugriffsfehlern die Netzwerkprüfung, Gastuhr, Zertifikate und Berechtigungen prüfen. Eine Zeitüberschreitung im Gastprotokoll kann einen einzelnen Download betreffen. Das vom Controller gesetzte Joblimit wird separat ausgewiesen.
- Bei einer unterbrochenen Sitzung oder fehlenden Abschlussmeldung unter **Instanzen** und **Wiederanlauf** den Providerzustand und die GitHub-Registrierung prüfen. Nur die bis zum Ausfall übermittelten Daten sind verfügbar.
- Ein Job kann Dateien im Gast beeinflussen. Die Kategorien sind Hinweise, ein leerer Bericht schließt Fehler nicht aus. Exitcode 0 betrifft den Runner-Prozess. Das Ergebnis des tatsächlich zugewiesenen Jobs in GitHub prüfen. Vorlagentests ohne JIT und Fehler vor dem Runner-Startauftrag erscheinen in der Vorlagenprüfung oder Überwachung.

### Aufbewahrung einstellen

Standard sind 14 Tage ab der letzten Änderung, einstellbar von 1 bis 90 Tagen für alle VM-Pools. Der Controller hält höchstens 10.000 Einträge und entfernt bei Überschreitung den ältesten. Abgelaufene Einträge verschwinden aus der Ansicht. Die Bereinigung erfolgt beim Öffnen der Datenbank, im laufenden Poolbetrieb stündlich und bei einer Änderung der Frist. Eine Verkürzung verlangt eine Bestätigung und löscht ältere Einträge sofort. Eine spätere Verlängerung stellt sie nicht wieder her.

Die Frist gilt ausschließlich für die strukturierten Diagnosen in der aktiven Datenbank. Die Zuweisungshistorie, das VM-Journal, die separaten Dienstprotokolle und bestehende Sicherungen behalten ihre eigene Aufbewahrung. Sicherungen von `pilot.db` entsprechend schützen und separat befristen.

## Zentraler Cache

Unter **Einstellungen → Zentraler Cache → Playwright** die Downloadadresse und die Richtlinie je Runner-Pool festlegen. Neue Pools beginnen mit **Aus**. Vor dem Einschalten den Gastagenten im Template aktualisieren und die CA installieren. Unter **Instanzen** zeigt der Controller die Pool-Revision, den Prüfzeitpunkt und das Ergebnis. [Gastprüfung und Messung](cache-pilot.md#native-linux-gäste) beschreiben den Ablauf bei Ausfällen.

## Manuell betreiben

1. Scheduling fortsetzen. Den Vollklon getrennt bestätigen. Erst jetzt werden Ressourcen angelegt. Unter **Instanzen** ausstehende Tasks über ihre UPID prüfen. Bei Quarantäne zuerst den tatsächlichen Zustand in Proxmox und das Vorgangsjournal abgleichen.
2. Hardware anwenden, Disk-Schritt abschließen und VM starten. Nur bei manueller Rechtevergabe nach dem Boot für die Gastidentifikation kurzzeitig `VM.GuestAgent.FileRead` auf der Ziel-VM erlauben und die Gastsitzung starten. Den Status aktualisieren. Sobald der Controller zum Entzug auffordert, das Recht entfernen. Vor der JIT-Registrierung prüft der Controller auch, dass weder Schreibzugriff noch uneingeschränkter Zugriff auf den Guest Agent bestehen.
3. Pausieren oder Leerlaufen verhindert neue Starts. Laufende Arbeit abschließen lassen. Eine Anbietersperre pausiert die zugehörigen Pools. Nach Entsperrung bleiben sie pausiert.
4. Nach Ende der Sitzung die VM herunterfahren. Offene Registrierungen auf der gestoppten VM abgleichen und bei Bedarf nach 75 Sekunden erneut prüfen. Erst danach die Löschung einschließlich Systemdisk bestätigen. Für den nächsten Durchlauf den Pool pausieren, bearbeiten und eine neue Vorschau erstellen.

## Token und Wiederherstellung

Der Controller speichert Betriebs- und ACL-Token unter verschiedenen Referenzen in `provider-secrets.enc`. In `setup.db` stehen die Referenzen. Vor dem ersten Speichern den externen Provider-Schlüssel einrichten. Bestehende Installationen mit `provider-secrets/` vor dem Neustart mit `statectl migrate-secrets` umstellen. Die [Anleitung zu Schlüsseln und Backups](geheimnisse-und-backups.md) beschreibt Migration, Rotation und Wiederherstellung.

Bei einer Änderung von Adresse, Betriebs-Token-ID oder CA beide verwendeten Geheimnisse erneut eingeben. Bei einem Wechsel der ACL-Token-ID das neue ACL-Geheimnis angeben. Nach einer Wiederherstellung vor der Freigabe von Schreibzugriffen Instanzen und offene Aufgaben abgleichen.

### Normaler Neustart

Der Controller sperrt alte Gastverbindungen und prüft je Cluster zuerst die gespeicherten UPIDs, den sichtbaren Bestand, die VM-Identitäten, die Gastgenerationen und offene GitHub-Registrierungen. Ein offener Auftrag wird weiter beobachtet. Ein erneuter Schreibversuch auf Verdacht entfällt. Bei unterbrochenen Sitzungen bleibt die VM während eines laufenden oder ungeklärten Jobs erhalten. Wenn die Prüfung fehlschlägt, zeigt **Wiederanlauf** den betroffenen Pool. Neue Starts im selben Cluster warten auf die Klärung.

### Freigabe nach Backup-Restore

1. Den bisherigen Controller nachweislich stoppen. Scheduling pausiert lassen und den zum wiederhergestellten Token-Speicher passenden Provider-Schlüssel bereitstellen.
2. Unter **Infrastruktur → Wiederanlauf** auf **Bestand prüfen** klicken. Die Prüfung liest Proxmox und GitHub und aktualisiert das lokale Journal. Sie löst keine externen VM- oder ACL-Änderungen aus.
3. Den Bericht mit Proxmox und GitHub vergleichen. Das Token sieht nur die durch ACLs freigegebenen Objekte in den konfigurierten Poolbereichen. Ein fehlender Eintrag belegt keine Löschung. Nicht erfasste VMs und mögliche Runner ohne Journaleintrag gesondert untersuchen. Sie werden weder übernommen noch gelöscht. Bei offenen Tasks erneut prüfen. Identitätskonflikte, Quarantäne oder unerreichbare Verbindungen vor der Freigabe klären.
4. **Wiederherstellung freigeben** innerhalb von fünf Minuten bestätigen. Der Controller wiederholt die Prüfung. Abweichungen im Bericht oder geänderte Konfigurations- und Richtlinienrevisionen erfordern eine neue Prüfung. Die Freigabe wird mit einem Prüfwert protokolliert. Der Entzug temporärer Gastleserechte kann jetzt wieder anlaufen.
5. Die erneute Wiederanlaufprüfung abwarten. Anschließend das Scheduling separat fortsetzen.
