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
