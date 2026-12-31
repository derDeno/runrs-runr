# Repository instructions

These instructions apply throughout the repository.

## Encoding safety

Use `apply_patch` or Python with explicit UTF-8 reads and writes for all file
edits. Do not edit project files with PowerShell `Get-Content`, `Set-Content`,
`-replace`, or ad hoc byte conversions. Preserve umlauts and other Unicode text.

## Component versions and commits

- On every push to `dev`, CI assigns independent `MAJOR.MINOR.PATCH` versions
  to the controller (including hostctl and statectl), host agent, Linux runner
  base, General and Android. Keep the upstream GitHub Actions runner version
  and runner compatibility contract separate.
- Use Conventional Commits. Mark breaking changes with `feat!:`, `fix(scope)!:`
  or a `BREAKING CHANGE:` footer. Use `feat:` for backward-compatible features
  and `fix:` for bug fixes. Other changes to shipped code default to patch.
  Split unrelated changes into separate commits when their severity differs.
- Paths determine which components change. Each takes its highest applicable
  bump once per push. Shared protocol changes affect controller and agent.
  Linux base changes affect all three runner images. Documentation and tests
  alone leave versions unchanged. Keep ownership in
  `.github/scripts/plan_build.py` current when adding or moving code.
- CI records versions in annotated `builds/vX.Y.Z` tags. Leave the initial
  `VERSION` seed and existing tags alone. Merge tagged dev history into main
  so stable builds and retries reuse the assigned versions. Use the component
  version for binaries and OCI labels, and the distribution tag for downloads.
  Repackaging an unchanged component must preserve its version.
- Publish plain numeric image tags on both branches, for example `:0.2.0`.
  Keep `:dev` and `:latest` as separate moving tags. Never prefix a version
  with `dev-` or replace a stable numeric tag with a dev build. Preserve the
  channel-specific runner contract aliases used for host setup.
- Run `python3 -m unittest discover -s .github/scripts` after changing these rules.

## Web UI

- Always use the app's custom dialogs for confirmations, alerts and prompts.
  Never use the browser's native `alert()`, `confirm()` or `prompt()` dialogs.
  Use `data-confirm` on form actions for the shared confirmation dialog,
  `SettingsDialog.vue` for custom interactions and the shared toast for notices.
  Localize all messages and action labels in English and German.
- Replace standalone back arrows on subpages with the shared breadcrumb
  navigation in `internal/webui/shell.html`. Use `Page.BreadcrumbParents` for
  the hierarchy. Link each parent, separate levels with a slash, and mark the
  unlinked current page with `aria-current="page"`. Localize the labels.
  Keep action icons and disclosure controls functional.
- Avoid nested cards. Keep outer cards, including the job and assignment
  filters. Inside a card, use flat lists, spacing, and thin dividers. Keep
  collapsible sections such as **Admin access** and fieldsets free of enclosing
  borders.
- Omit the middle dot (U+00B7) as a separator throughout the UI, including
  links, status text, metadata, summaries, and browser tab titles. Use the
  shared `.items` layout for groups of links or values so they wrap on narrow
  screens. Use parentheses or commas for related details in running text.
- Keep **Save network** as the last action on the Network page. Leave out the
  **Continue to GitHub Apps** link below it. Keep GitHub Apps accessible from
  Settings and the sidebar.
- Limit visual changes to the requested scope. Preserve unrelated styling,
  layout, and behavior in both German and English.
