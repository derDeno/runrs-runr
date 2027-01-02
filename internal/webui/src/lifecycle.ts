// Keys are also the names in the immutable pool revision.
export const lifecycleFields = [
  ['Ready', 'Maximum reserve age', 60, 2592000],
  ['Lifetime', 'Maximum VM age', 60, 2592000],
  ['Boot', 'VM start timeout', 10, 3600],
  ['Registration', 'Guest registration timeout', 10, 3600],
  ['Pickup', 'Job pickup timeout', 10, 3600],
  ['Job', 'Job runtime limit', 10, 21600],
  ['Abort', 'Runner stop acknowledgement', 10, 300],
  ['Disposal', 'Shutdown or deletion timeout', 10, 3600],
] as const
export type Lifecycle = Partial<Record<(typeof lifecycleFields)[number][0], number>>
export const admissionReasons = {
  lifetime: 'Maximum VM age',
  ready: 'Maximum reserve age',
  registration: 'Guest registration timeout',
} as const
