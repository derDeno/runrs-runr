package webui

var german = map[string]string{
	"Language":       "Sprache",
	"Color scheme":   "Farbschema",
	"System":         "System",
	"Light":          "Hell",
	"Dark":           "Dunkel",
	"Show password":  "Passwort anzeigen",
	"Menu":           "Menü",
	"Operations":     "Betrieb",
	"Overview":       "Übersicht",
	"Job queue":      "Jobwarteschlange",
	"Assignments":    "Zuweisungen",
	"Audit log":      "Aktivitätsprotokoll",
	"Administration": "Verwaltung",
	"Settings":       "Einstellungen",
	"Sign out":       "Abmelden",

	"Use your administrator account to manage runners.": "Melde dich mit deinem Administratorkonto an, um Runner zu verwalten.",

	"Username":                       "Benutzername",
	"Password":                       "Passwort",
	"Sign in":                        "Anmelden",
	"Controller build":               "Controller-Version",
	"Managed through this interface": "Verwaltung über diese Oberfläche",

	"Network, apps and runner profiles are configured in files.": "Netzwerk, Apps und Runner-Profile werden in Dateien konfiguriert.",

	"Browser preferences": "Browsereinstellungen",

	"Changes apply immediately and are saved in this browser.": "Änderungen werden sofort übernommen und in diesem Browser gespeichert.",

	"New jobs":           "Neue Jobs",
	"New starts paused":  "Neue Starts pausiert",
	"Resume starts":      "Starts fortsetzen",
	"New starts enabled": "Neue Starts aktiviert",
	"Pause starts":       "Starts pausieren",
	"Manage GitHub Apps": "GitHub Apps verwalten",

	"Repository selection must match the runner group's access settings in GitHub.": "Die Repository-Auswahl muss mit den Zugriffsrechten der Runner-Gruppe auf GitHub übereinstimmen.",

	"Pilot enabled":               "Pilot aktiviert",
	"Observe only":                "Nur beobachten",
	"Test connection":             "Verbindung testen",
	"Access":                      "Zugriff",
	"active":                      "aktiv",
	"paused":                      "pausiert",
	"disconnected":                "getrennt",
	"Save access":                 "Zugriff speichern",
	"Remove from pilot":           "Aus Pilotbetrieb entfernen",
	"Enable pilot":                "Pilotbetrieb aktivieren",
	"Exclude repository":          "Repository ausschließen",
	"Select repository":           "Repository auswählen",
	"No installations connected.": "Keine Installationen verbunden.",
	"Configure a host":            "Host einrichten",
	"Host enrollment":             "Host registrieren",
	"Enrollment code":             "Registrierungscode",

	"Save the code in the enrollment file on the Linux host and run": "Speichere den Code in der Registrierungsdatei auf dem Linux-Host. Starte dann",

	"Host name":               "Hostname",
	"Create invitation":       "Einladung erstellen",
	"Draining":                "Nimmt keine neuen Jobs an",
	"Last contact":            "Letzter Kontakt",
	"Offline or stale":        "Offline oder veraltet",
	"bytes available RAM":     "Byte RAM verfügbar",
	"agent slots":             "Agentenplätze",
	"Agent build":             "Agentenversion",
	"Image build":             "Image-Version",
	"Local image unavailable": "Lokales Image nicht verfügbar",
	"GitHub runner":           "GitHub-Runner",
	"unknown":                 "unbekannt",
	"Agent and runner versions are unavailable.": "Agenten- und Runner-Versionen sind nicht verfügbar.",
	"bytes free":                     "Byte frei",
	"Reported fingerprint":           "Gemeldeter Fingerabdruck",
	"Fingerprint from the host":      "Fingerabdruck vom Host",
	"Approve host":                   "Host freigeben",
	"Accept new jobs":                "Neue Jobs annehmen",
	"Drain host":                     "Keine neuen Jobs annehmen",
	"Revoke host access":             "Host-Zugriff entziehen",
	"No hosts registered.":           "Keine Hosts registriert.",
	"The host listener is disabled.": "Der Host-Listener ist deaktiviert.",

	"Limits apply to new starts. Leave parallel slots blank to inherit the configured limit. Cache budgets apply when namespaces become idle.": "Die Limits gelten für neue Starts. Lass das Feld für parallele Jobs leer, um das konfigurierte Limit zu übernehmen. Cache-Budgets greifen, sobald Namespaces inaktiv sind.",

	"Parallel slots":       "Parallele Jobs",
	"CPU reserve":          "CPU-Reserve",
	"RAM reserve (bytes)":  "RAM-Reserve (Byte)",
	"Disk reserve (bytes)": "Speicherplatzreserve (Byte)",
	"Cache budget (bytes)": "Cache-Budget (Byte)",
	"Cache age (hours)":    "Cache-Alter (Stunden)",
	"Clear host override":  "Host-Ausnahme löschen",
	"Save policy":          "Richtlinie speichern",
	"Time":                 "Zeitpunkt",
	"Action":               "Aktion",
	"Target":               "Ziel",
	"Detail":               "Details",
	"No audit entries.":    "Keine Protokolleinträge.",
	"The controller is observing GitHub jobs.": "Der Controller beobachtet GitHub-Jobs.",

	"Connect an organization and configure a host to enable scheduling.": "Verbinde eine Organisation und richte einen Host ein, um die Jobplanung zu aktivieren.",

	"Host setup": "Host-Einrichtung",

	"Enable pilot scheduling in the controller configuration to use these settings.": "Aktiviere den Pilotbetrieb in der Controller-Konfiguration, um diese Einstellungen zu nutzen.",

	"Phase":                     "Phase",
	"Reason":                    "Grund",
	"Runner ID":                 "Runner-ID",
	"Job ID":                    "Job-ID",
	"Pilot scheduling":          "Pilotbetrieb",
	"Refresh":                   "Aktualisieren",
	"Queued":                    "Wartend",
	"In progress":               "In Arbeit",
	"Completed":                 "Abgeschlossen",
	"Connect your first runner": "Ersten Runner verbinden",

	"Start with the controller addresses, then connect GitHub and add a host.": "Lege die Controller-Adressen fest, verbinde GitHub und füge einen Host hinzu.",

	"Set up controller":              "Controller einrichten",
	"All jobs":                       "Alle Jobs",
	"GitHub sync":                    "GitHub-Abgleich",
	"GitHub access":                  "GitHub-Zugriff",
	"Organization":                   "Organisation",
	"Last successful reconciliation": "Letzter erfolgreicher Abgleich",
	"Profile":                        "Profil",
	"All":                            "Alle",
	"Filter":                         "Filtern",
	"Reset":                          "Zurücksetzen",

	"Includes up to 50 completed jobs per repository.": "Enthält bis zu 50 abgeschlossene Jobs pro Repository.",

	"Runner / job ID":          "Runner- / Job-ID",
	"State changed":            "Letzte Änderung",
	"No matching assignments.": "Keine passenden Zuweisungen.",

	"Assignments appear when pilot scheduling is enabled.": "Zuweisungen erscheinen, sobald der Pilotbetrieb aktiv ist.",

	"Scheduling":                   "Jobplanung",
	"Attempt":                      "Versuch",
	"Eligible hosts":               "Geeignete Hosts",
	"No jobs match these filters.": "Keine Jobs passen zu diesen Filtern.",
	"No observed jobs yet.":        "Bisher wurden keine Jobs erfasst.",
	"Setup window closed":          "Zeitfenster abgelaufen",

	"Restart the controller to open a new 15-minute window.": "Starte den Controller neu, um ein neues Zeitfenster von 15 Minuten zu öffnen.",

	"Choose a password for": "Wähle ein Passwort für",
	"minimum characters":    "Mindestanzahl Zeichen",
	"Repeat password":       "Passwort wiederholen",
	"Create account":        "Konto erstellen",
	"Time left for setup":   "Verbleibende Zeit",
	"Settings saved":        "Einstellungen gespeichert",

	"Administrator account created":     "Administratorkonto erstellt",
	"Dismiss notification":              "Benachrichtigung schließen",
	"Enrollment code created":           "Registrierungscode erstellt",
	"Invalid setup form.":               "Ungültiges Einrichtungsformular.",
	"Could not initialize credentials.": "Die Anmeldedaten konnten nicht eingerichtet werden.",

	"Could not save controller setup. Check that the volume is writable.": "Die Einrichtung konnte nicht gespeichert werden. Prüfe, ob das Volume beschreibbar ist.",
	"Browser preferences could not be saved.":                             "Die Browser-Einstellungen konnten nicht gespeichert werden.",

	"remove-app":                             "GitHub App entfernen",
	"Remove from controller":                 "Aus Controller entfernen",
	"GitHub App removed from the controller": "GitHub App aus dem Controller entfernt",
	"Download runrs-runr logo (PNG)":         "runrs-runr-Logo herunterladen (PNG)",
	"Set the App logo on GitHub":             "App-Logo auf GitHub einstellen",

	"GitHub could not verify the App with these credentials": "GitHub konnte die App mit diesen Zugangsdaten nicht verifizieren.",

	"Remove this GitHub App and its installations from the controller?": "Diese GitHub App und ihre Installationen aus dem Controller entfernen?",

	"Controller HTTPS address":          "HTTPS-Adresse des Controllers",
	"Agent HTTPS address":               "HTTPS-Adresse für Agenten",
	"Admin access":                      "Admin-Zugriff",
	"Admin interface address":           "Adresse der Admin-Oberfläche",
	"Use controller HTTPS address":      "HTTPS-Adresse des Controllers verwenden",
	"Direct HTTP on the published port": "Direkt per HTTP am freigegebenen Port",
	"Use a separate HTTPS address":      "Separate HTTPS-Adresse verwenden",
	"Separate admin HTTPS address":      "Separate Admin-HTTPS-Adresse",

	"Used for GitHub webhooks and, by default, the admin interface.": "Für GitHub-Webhooks und standardmäßig auch für die Admin-Oberfläche.",

	"Use the controller’s LAN IP and published port, or a hostname reachable by the agents.": "Verwende die LAN-IP des Controllers mit dem freigegebenen Port oder einen Hostnamen, den die Agenten erreichen können.",

	"Parallel jobs per Linux host":        "Parallele Jobs pro Linux-Host",
	"Save network":                        "Netzwerk speichern",
	"Continue to GitHub Apps →":           "Weiter zu GitHub Apps →",
	"GitHub Apps and organizations":       "GitHub Apps und Organisationen",
	"Install on GitHub":                   "Auf GitHub installieren",
	"Choose organization":                 "Organisation auswählen",
	"selected repositories":               "ausgewählte Repositories",
	"GitHub organization":                 "GitHub-Organisation",
	"Select an organization":              "Organisation auswählen",
	"Load repositories and runner groups": "Repositories und Runner-Gruppen laden",

	"Install this App in the GitHub organization, then choose the organization again.": "Installiere diese App in der GitHub-Organisation und wähle die Organisation erneut aus.",

	"Private repositories for": "Private Repositories für",

	"Give the App access to a private repository from its installation settings on GitHub.": "Gib der App in den Installationseinstellungen auf GitHub Zugriff auf ein privates Repository.",

	"Runner group":                              "Runner-Gruppe",
	"Create a new private group":                "Neue private Gruppe erstellen",
	"New group name":                            "Neuer Gruppenname",
	"Save organization and runner group":        "Organisation und Runner-Gruppe speichern",
	"Create a GitHub App":                       "GitHub App erstellen",
	"App name":                                  "App-Name",
	"Owning organization, optional":             "Eigentümerorganisation (optional)",
	"Leave empty for your GitHub account":       "Für dein GitHub-Konto leer lassen",
	"Allow installation in other organizations": "Installation in anderen Organisationen erlauben",
	"Prepare GitHub registration":               "GitHub-Registrierung vorbereiten",
	"Import an existing GitHub App":             "Bestehende GitHub App importieren",

	"Use the same app name when replacing its credentials. The app needs Actions read, organization Self-hosted runners write, and the Workflow job webhook subscription.": "Verwende beim Ersetzen der Zugangsdaten denselben App-Namen. Die App benötigt Lesezugriff auf Actions, Schreibzugriff auf selbst gehostete Runner der Organisation und ein Webhook-Abonnement für Workflow-Jobs.",

	"Local app name":             "Lokaler App-Name",
	"Private key (PEM)":          "Privater Schlüssel (PEM)",
	"Webhook secret":             "Webhook-Geheimnis",
	"Verify and save App":        "App prüfen und speichern",
	"Runner hosts":               "Runner-Hosts",
	"Download enrollment bundle": "Registrierungspaket herunterladen",
	"Platform":                   "Plattform",
	"Runner profiles":            "Runner-Profile",
	"Linux base":                 "Linux-Basis",

	"Give trusted General jobs a private Docker daemon": "Vertrauenswürdigen General-Jobs einen privaten Docker-Daemon bereitstellen",

	"macOS CI accounts": "CI-Konten für macOS",

	"Enter the local standard account for each organization this Mac should serve.": "Gib für jede Organisation, die diesen Mac nutzen soll, ein lokales Standardkonto an.",

	"Save host": "Host speichern",

	"Transfer the bundle to the host, extract it, and run": "Übertrage das Paket auf den Host und entpacke es. Starte dann",

	"with the matching":   "mit dem passenden",
	"agent release asset": "Agentenarchiv",

	"On macOS, pass the matching runner archive and the path to a prepared Apple silicon Flutter SDK as two further arguments. Install and initialize Xcode on the Mac before running the installer.": "Übergib unter macOS das passende Runner-Archiv und den Pfad zum vorbereiteten Flutter SDK für Apple Silicon als zwei weitere Argumente. Installiere und initialisiere Xcode vor der Ausführung.",

	"The enrollment code is valid for 15 minutes. Compare the fingerprint with the agent log and approve it in": "Der Registrierungscode gilt 15 Minuten. Vergleiche den Fingerabdruck mit dem Agentenprotokoll und bestätige ihn unter",

	"Resource budgets": "Ressourcenbudgets",

	"Choose budgets before downloading the host bundle. To change the runtime limits on a provisioned host, update its agent configuration as part of maintenance.": "Lege die Budgets vor dem Download des Host-Pakets fest. Um Laufzeitlimits auf einem eingerichteten Host zu ändern, aktualisiere die Agentenkonfiguration bei der Wartung.",

	"CPU cores":                              "CPU-Kerne",
	"RAM (MiB)":                              "RAM (MiB)",
	"Minimum free disk (MiB)":                "Freier Speicherplatz (mind. MiB)",
	"Concurrent jobs for this profile":       "Parallele Jobs für dieses Profil",
	"Save budget":                            "Budget speichern",
	"Manage host reserves and cache budgets": "Host-Reserven und Cache-Budgets verwalten",
	"Run a test job":                         "Testjob ausführen",

	"Before enabling starts under Scheduling, confirm that a private repository is selected and an approved host reports the requested profile. Save this workflow on the repository’s default branch. For the other profiles, use": "Prüfe vor der Freigabe neuer Starts unter Jobplanung, ob ein privates Repository ausgewählt ist und ein freigegebener Host das gewünschte Profil meldet. Speichere den Workflow im Standardbranch des Repositorys. Für andere Profile verwende",

	"or":                            "oder",
	"Connect an organization first": "Zuerst eine Organisation verbinden",
	"Test workflow":                 "Test-Workflow",
	"Check observed jobs and runner assignments": "Jobs und Runner-Zuweisungen prüfen",

	"Review the App permissions at GitHub. After returning, install the App in the organization you want to connect.": "Prüfe die App-Berechtigungen auf GitHub. Installiere die App nach deiner Rückkehr in der Organisation, die du verbinden möchtest.",

	"Continue to GitHub":                      "Weiter zu GitHub",
	"Cancel":                                  "Abbrechen",
	"Appearance":                              "Darstellung",
	"Language and color scheme":               "Sprache und Farbschema",
	"Installations and repository access":     "Installationen und Repository-Zugriff",
	"Pause or resume new jobs":                "Neue Starts pausieren oder fortsetzen",
	"Resource limits":                         "Ressourcenlimits",
	"Reserves, concurrency and cache":         "Reserven, Parallelität und Cache",
	"Network":                                 "Netzwerk",
	"Controller and agent addresses":          "Controller- und Agentenadressen",
	"Register apps and connect organizations": "Apps registrieren und Organisationen verbinden",
	"Platforms and enrollment bundles":        "Plattformen und Registrierungspakete",
	"CPU, memory and disk budgets":            "CPU, RAM und Speicherplatz",
	"Check your first GitHub Actions job":     "Ersten GitHub-Actions-Job prüfen",
	"Assignment history":                      "Zuweisungsverlauf",
	"Create administrator account":            "Administratorkonto erstellen",
	"Please wait a second and try again.":     "Warte eine Sekunde und versuche es erneut.",
	"Administrator session limit reached.":    "Maximale Anzahl an Administratorsitzungen erreicht.",
	"The username or password was incorrect.": "Benutzername oder Passwort ist falsch.",

	"Enter the same password twice and check the minimum length.": "Gib zweimal dasselbe Passwort ein und beachte die Mindestlänge.",

	"Invitation expires in 15 minutes. Transfer the code securely to the host.": "Die Einladung läuft nach 15 Minuten ab. Übertrage den Code sicher auf den Host.",

	"GitHub App repository metadata and Actions access verified": "Zugriff der GitHub App auf Repository-Metadaten und Actions bestätigt",

	"Pending":               "Ausstehend",
	"Unknown":               "Unbekannt",
	"success":               "erfolgreich",
	"failure":               "fehlgeschlagen",
	"cancelled":             "abgebrochen",
	"skipped":               "übersprungen",
	"timed_out":             "Zeitüberschreitung",
	"action_required":       "Aktion erforderlich",
	"stale":                 "veraltet",
	"New starts are paused": "Neue Starts sind pausiert",

	"Installation or repository is paused or excluded": "Installation oder Repository pausiert oder ausgeschlossen",

	"Outside the pilot routing targets": "Kein Ziel für den Pilotbetrieb",

	"No fresh host meets the profile and resource requirements": "Kein kürzlich aktiver Host erfüllt die Profil- und Ressourcenanforderungen",

	"Eligible hosts are occupied":    "Geeignete Hosts sind belegt",
	"Profile parallel limit reached": "Limit für parallele Jobs im Profil erreicht",
	"Waiting for FIFO placement":     "Wartet auf Zuweisung nach Eingangsreihenfolge",
	"invited":                        "eingeladen",
	"pending approval":               "Freigabe ausstehend",
	"enrolled":                       "registriert",
	"revoked":                        "Zugriff entzogen",
	"reserved":                       "reserviert",
	"requesting":                     "angefordert",
	"registered":                     "registriert",
	"canceling":                      "wird abgebrochen",
	"uncertain":                      "unklar",
	"draining":                       "wird geleert",
	"closed":                         "geschlossen",
	"prepared":                       "vorbereitet",
	"starting":                       "startet",
	"running":                        "läuft",
	"exited":                         "beendet",
	"blocked":                        "blockiert",
	"cleaned":                        "bereinigt",
	"rejected":                       "abgelehnt",
	"profile":                        "Profil",
	"host":                           "Host",
	"host-profile":                   "Host-Profil",
	"sign in":                        "Anmeldung",
	"initialize controller":          "Controller eingerichtet",
	"network":                        "Netzwerk",
	"pause":                          "Starts pausieren",
	"resume":                         "Starts fortsetzen",
	"connection":                     "Verbindung",
	"repository":                     "Repository",
	"pilot":                          "Pilotbetrieb",
	"test connection":                "Verbindung testen",
	"invite":                         "Einladung",
	"approve":                        "Freigabe",
	"revoke":                         "Zugriff entziehen",
	"drain":                          "Keine neuen Jobs annehmen",
	"accept jobs":                    "Jobs annehmen",
	"limits":                         "Limits",
	"Access verified":                "Zugriff bestätigt",
	"requested":                      "angefordert",
	"completed":                      "abgeschlossen",
	"configuration changed; reload this page": "Konfiguration geändert. Lade die Seite neu.",

	"configuration changed; reload this page and try again": "Konfiguration geändert. Lade die Seite neu und versuche es erneut.",

	"enter an HTTPS address with an optional port and no path": "Gib eine HTTPS-Adresse ohne Pfad an. Der Port ist optional.",
	"enter a separate administrator HTTPS address":             "Gib eine separate HTTPS-Adresse für die Admin-Oberfläche an.",
	"select an administrator access mode":                      "Wähle aus, wie du die Admin-Oberfläche erreichen willst.",

	"select one or two parallel jobs per Linux host": "Wähle einen oder zwei parallele Jobs pro Linux-Host.",
	"unknown runner profile":                         "Unbekanntes Runner-Profil.",

	"set CPU, memory, free disk and a positive parallel job limit": "Gib CPU-Kerne, RAM, freien Speicherplatz und eine positive Anzahl paralleler Jobs an.",

	"enter a host name and select its platform and profiles": "Gib einen Hostnamen ein und wähle Plattform und Profile aus.",

	"select each supported profile once": "Wähle jedes unterstützte Profil höchstens einmal aus.",

	"select macOS only on Apple silicon and Android only on Linux x64": "macOS setzt Apple Silicon voraus, Android benötigt Linux x64.",

	"save the agent HTTPS address first": "Speichere zuerst die HTTPS-Adresse für Agenten.",

	"enter a distinct standard macOS account for each selected organization": "Gib für jede ausgewählte Organisation ein eigenes macOS-Standardkonto an.",

	"connect a GitHub organization and enter its macOS CI account": "Verbinde eine GitHub-Organisation und gib ihr macOS-CI-Konto an.",

	"use a lowercase app name with letters, digits and hyphens": "Verwende für den App-Namen Kleinbuchstaben, Ziffern und Bindestriche.",

	"save the controller HTTPS address before creating a GitHub App": "Speichere die HTTPS-Adresse des Controllers, bevor du eine GitHub App erstellst.",

	"an app with this name is already connected": "Eine App mit diesem Namen ist bereits verbunden.",
	"enter a valid GitHub organization login":    "Gib einen gültigen GitHub-Organisationsnamen ein.",

	"GitHub App registration expired or belongs to a different admin session": "Die GitHub-App-Registrierung ist abgelaufen oder gehört zu einer anderen Sitzung.",

	"choose a new name to connect a different GitHub App": "Wähle für eine andere GitHub App einen neuen Namen.",

	"unknown GitHub App": "Unbekannte GitHub App.",

	"install the app in the GitHub organization first": "Installiere die App zuerst in der GitHub-Organisation.",

	"select at least one private repository accessible to this installation": "Wähle mindestens ein privates Repository aus, auf das diese Installation Zugriff hat.",

	"choose a lowercase runner group name with letters, digits and hyphens": "Verwende für die Runner-Gruppe Kleinbuchstaben, Ziffern und Bindestriche.",

	"choose a private runner group or create one for the selected repositories": "Wähle eine private Runner-Gruppe oder erstelle eine für die ausgewählten Repositories.",

	"this organization is already connected": "Diese Organisation ist bereits verbunden.",

	"save the host and agent address before downloading a bundle": "Speichere Host und Agentenadresse vor dem Herunterladen des Pakets.",

	"General with Docker needs at least 256 MiB for runner and daemon combined": "General mit Docker benötigt mindestens 256 MiB für Runner und Daemon zusammen.",

	"pause the installation and wait for its reservations to clear before disconnecting": "Pausiere die Installation und warte vor dem Trennen, bis alle Reservierungen freigegeben sind.",

	"an installation for this organization is already selected for the pilot": "Für diese Organisation ist bereits eine Installation im Pilotbetrieb.",

	"drain the host before revoking its access":      "Stoppe zuerst die Annahme neuer Jobs auf diesem Host.",
	"wait for the host's reservation to clear":       "Warte, bis die Reservierung des Hosts freigegeben ist.",
	"host has an unfinished local assignment":        "Der Host hat noch eine offene lokale Zuweisung.",
	"CPU or cache age limit exceeds supported range": "CPU- oder Cache-Alterslimit außerhalb des unterstützten Bereichs.",

	"wait for the pending assignment to finish cleanup": "Warte, bis die offene Zuweisung bereinigt ist.",

	"pause new starts in Administration before changing this configuration": "Pausiere neue Starts unter Jobplanung, bevor du diese Konfiguration änderst.",

	"wait for current assignments to finish and clean up": "Warte, bis alle Zuweisungen abgeschlossen und bereinigt sind.",

	"invalid host name": "Ungültiger Hostname.",

	"host has no pending enrollment with that fingerprint": "Für diesen Host liegt keine Registrierung mit diesem Fingerabdruck vor.",

	"Your session has expired. Sign in again.": "Deine Sitzung ist abgelaufen. Melde dich erneut an.",
	"parallel limit must be between 0 and %d":  "Die Anzahl paralleler Jobs muss zwischen 0 und %d liegen.",

	"Leaving this page will discard your changes. Continue?": "Beim Verlassen dieser Seite gehen deine Änderungen verloren. Fortfahren?",

	"Revoke access for this host?": "Zugriff für diesen Host entziehen?",
	"Edit host":                    "Host bearbeiten",
}
