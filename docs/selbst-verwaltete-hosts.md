# Selbst verwaltete Hosts

Unter **Hosts** stehen dauerhaft eingerichtete Maschinen mit eigenem Agenten. Sie behalten ihre Registrierung beim Start, Stopp oder Ausfall eines VM-Pools. Der Controller wählt für die automatische VM-Entsorgung ausschließlich erfasste Pool-Instanzen mit geprüfter Identität aus. Ein gleichlautender Host- und Poolname stellt keine Verbindung her.

## Jobs zuordnen

- Bestehende Linux-Hosts führen Container mit ihren bisherigen Profilen und Slotgrenzen aus. Für neue VM-Pools eigene Labels verwenden.
- Einen Mac nur für vertrauenswürdige Workflows einsetzen. Die zugelassenen privaten Repositories auch in der GitHub-Runner-Gruppe einschränken und ungeprüften Code aus Forks ausschließen. Ein Label allein begrenzt den Zugriff nicht.
- Pro GitHub-Installation ein eigenes abgemeldetes Standardkonto ohne Administratorrechte einrichten. Keine privaten Daten oder dauerhaften Signierschlüssel hinterlegen. Der Mac führt höchstens einen Job gleichzeitig aus.
- Bei Einrichtung über die Weboberfläche muss die Installations-ID in der Hostkonfiguration und im Agentenbericht stehen. Die Hostdetails zeigen die gemeldeten IDs. Bei dateibasierter Einrichtung gilt zusätzlich zur Scheduler-Konfiguration die lokale Zuordnung des Agenten. Bei Änderungen zuerst den Host leerlaufen lassen und den Agenten mit der aktualisierten Zuordnung starten.

## Was nach einem Mac-Job bleibt

Der Agent legt unter `work_root/jobs/<Auftrags-ID>` eigene Kopien der Werkzeuge, das Arbeitsverzeichnis, temporäre Dateien und ein privates Home an. Für Xcode `RUNRS_RUNR_DERIVED_DATA` verwenden. Der Workflow muss einen für die Signierung benötigten Schlüsselbund selbst am Pfad `RUNRS_RUNR_KEYCHAIN` erstellen und ausdrücklich auswählen. Den Anmeldeschlüsselbund und dauerhafte Suchlisten unverändert lassen.

Nach Ende des Workers überprüft der Agent die Zuordnung zum CI-Konto. Er beendet zurückgebliebene Prozesse des übernommenen Kontos und entfernt das Jobverzeichnis einschließlich Home, Schlüsselbund und Build-Daten. Erst danach entfernt er den Auftragsdatensatz. Pub- und SwiftPM-Caches bleiben je Installation und Werkzeugversion erhalten. Dateien außerhalb des Jobverzeichnisses können ebenfalls bestehen bleiben. Native Jobs teilen sich das Betriebssystem.

## Wenn neue Jobs gesperrt sind

1. Den Host in **Hosts** leerlaufen lassen. Bei ungeklärtem Runner-Zustand oder fehlgeschlagener Bereinigung bleiben alle Slots für neue Arbeit gesperrt. Stopp und Abbruch bleiben möglich. Andere Hosts können weiterarbeiten.
2. In den Hostdetails und im Agentenprotokoll die betroffene Auftrags-ID prüfen. Den Zustand mit GitHub und den lokalen Prozessen oder Containern abgleichen. Auf dem Mac die Konto-ID, Gruppen, Pfade, Eigentümer und Berechtigungen prüfen. Der Agent ordnet verwaiste Verzeichnisse keinem neuen Auftrag zu.
3. Bei geänderten Konten oder Pfaden die ursprüngliche Zuordnung nur nach Identitätsprüfung wiederherstellen. Keine Auftragsdaten löschen, um eine Sperre zu umgehen. Unbekannte Reste separat untersuchen. Bei ungeklärter Integrität die Maschine isoliert lassen und aus einem vertrauenswürdigen Stand neu aufsetzen.
4. Eine fehlgeschlagene Bereinigung beendeter Jobs versucht der Agent erneut. Erst nach einem frischen Bericht ohne Sperre und nach Prüfung aller laufenden Jobs den Host wieder freigeben.
