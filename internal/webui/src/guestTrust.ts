import { t } from './store'

export const guestClasses = ['', 'docker', 'sudo', 'docker-sudo'] as const
export type GuestTrust = (typeof guestClasses)[number]
export function trustName(trust: GuestTrust = '') {
  switch (trust) {
    case 'docker':
      return 'Docker'
    case 'sudo':
      return 'sudo'
    case 'docker-sudo':
      return 'Docker + sudo'
    default:
      return t('Unprivileged')
  }
}
