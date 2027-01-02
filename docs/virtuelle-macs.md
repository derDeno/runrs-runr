# Separater Pilot für virtuelle Macs

**Entscheidung offen.** Für den Versuch ist Apples Virtualization.framework auf einem dedizierten Apple-Silicon-Mac vorgesehen. Bestehende [physische Macs](selbst-verwaltete-hosts.md) bleiben separat verfügbar. Der Linux-KVM-Pilot nimmt keine macOS-Gäste an. Das vorgesehene Label `rr-vm-macos-pilot` bleibt bis zur technischen und organisatorischen Freigabe unbenutzt.

## Voraussetzungen

1. Die zuständigen Lizenzverantwortlichen prüfen die [Apple-Lizenzbedingungen](https://www.apple.com/legal/sla/) für die konkreten Host- und Gastversionen, das Gerät, CI-Nutzung und zulässige Gleichzeitigkeit. Version, Zeitpunkt, Freigabe und Grenzen dokumentieren. Ohne Bestätigung bleibt die Kapazität null.
2. Einen isolierten Host ohne produktive Signierschlüssel, ein privates Test-Repository und eine separate GitHub-Runner-Gruppe festlegen. Zunächst genau eine VM zulassen. Das ist eine Versuchsgrenze und keine Aussage über erlaubte Lizenzzahlen. Den physischen Runner auf dem Laborgerät während des Versuchs leerlaufen lassen.
3. Bau und Wiederherstellung des Images mit freigegebenem Restore-Image, Hardwaremodell, Betriebssystemversion, Disk, Maschinenkennung und Hilfsspeicher protokollieren. Das [Hardwaremodell auf dem Zielgerät prüfen](https://developer.apple.com/documentation/virtualization/vzmachardwaremodel). Bei Wiederherstellung derselben VM die ursprüngliche [Plattformkonfiguration](https://developer.apple.com/documentation/virtualization/vzmacplatformconfiguration) erhalten. Für neue Instanzen eigene Identitäten und getrennte beschreibbare Datenträger verlangen. Niemals einen registrierten Runner oder eine laufende Anmeldung in die Vorlage aufnehmen.

## Abnahmematrix

| Prüfung | Erforderlicher Nachweis | Stand |
|---|---|---|
| Gerätebindung | Hostwechsel oder inkompatibles Modell sperrt den Start ohne Ersatzroute | offen |
| Gastidentität | Eigener lokaler Kanal zur VM, frischer Schlüssel, TLS-Besitznachweis, genau ein Job pro Generation, Wiederholung abgewiesen | offen |
| Xcode und Swift | Identischer Projektcommit auf physischem Mac und Gast, Versionen, Build, Tests, Laufzeit, RAM und Diskspitzen | offen |
| Simulatoren | Benötigte Runtimes installieren, booten, UI-Tests ausführen und nach Neustart wiederholen. Fehlende Funktionen pro Ziel dokumentieren | offen |
| Signierung | Zuerst unsigniert, dann nur mit freigegebener Testidentität und temporärem Schlüsselbund. Signatur prüfen und im Folgegast vollständige Abwesenheit der Testschlüssel nachweisen | offen |
| Parallelität | Erst nach Freigabe Last erhöhen. Grenzen für CPU, RAM, Speicher, Lizenzen und thermische Belastung gemeinsam einhalten | offen |
| Fehler und Restore | Abbruch beim Klon, Neustart vor und nach JIT, verlorene Verbindung, unvollständiges Inventar und Wiederherstellung ohne zweite Registrierung prüfen | offen |
| Entsorgung | Ausschließlich eindeutig eigene Gastdaten entfernen. Bei Identitätszweifel sperren. Physische Kontrollmaschine und fremde VM unverändert | offen |

Für jeden Lauf Hostkennung, Template-Revision, Gastgeneration, Job-ID und Prüfergebnis festhalten. Keine privaten Schlüssel, JIT-Daten oder exportierten Schlüsselbunde protokollieren. Bei einer Regression neue VM-Starts sperren, laufende Jobs kontrolliert abschließen und den geprüften Workflow mit physischem Label explizit wiederherstellen. Keine automatische Umleitung. Erst nach allen Nachweisen über den produktiven Adapter entscheiden.
