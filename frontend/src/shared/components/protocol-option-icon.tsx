import type { ClientProtocolOption } from './client-protocols'
import { ProtocolIcon } from './protocol-icon'

/** Keep protocol pickers visually aligned across test runs and resource forms. */
export function ProtocolOptionIcon({ option }: { option: Pick<ClientProtocolOption, 'id' | 'plugin'> }) {
  return <ProtocolIcon protocol={option.id} plugin={option.plugin} size={21} />
}
