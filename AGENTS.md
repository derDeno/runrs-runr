# Repository instructions

These instructions apply throughout the repository.

## Encoding safety

Use `apply_patch` or Python with explicit UTF-8 reads and writes for all file
edits. Do not edit project files with PowerShell `Get-Content`, `Set-Content`,
`-replace`, or ad hoc byte conversions. Preserve umlauts and other Unicode text.

## Web UI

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
