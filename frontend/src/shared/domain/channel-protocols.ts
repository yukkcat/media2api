import type { components } from '@/shared/api/generated'
import { protocolDisplayName } from './protocol-display'

export type Channel = components['schemas']['Channel']

export const protocolLabels: Record<Channel['protocol'], string> = {
  OPENAI: protocolDisplayName('OPENAI'),
  GEMINI: protocolDisplayName('GEMINI'),
  MEDIA2API: protocolDisplayName('MEDIA2API'),
  CUSTOM: protocolDisplayName('CUSTOM'),
  FAKE: protocolDisplayName('FAKE'),
}
