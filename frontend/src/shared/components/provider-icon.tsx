import type { ComponentType, CSSProperties } from 'react'
// Import the rendered glyphs directly: brand barrels also attach Avatar and
// Combine helpers, which pull the Lobe UI and theme runtime into resource pages.
import Recraft from '@lobehub/icons/es/Recraft/components/Mono'
import AdobeFirefly from '@lobehub/icons/es/AdobeFirefly/components/Mono'
import AdobeFireflyColor from '@lobehub/icons/es/AdobeFirefly/components/Color'
import Flux from '@lobehub/icons/es/Flux/components/Mono'
import Stability from '@lobehub/icons/es/Stability/components/Mono'
import StabilityColor from '@lobehub/icons/es/Stability/components/Color'
import Hunyuan from '@lobehub/icons/es/Hunyuan/components/Mono'
import HunyuanColor from '@lobehub/icons/es/Hunyuan/components/Color'
import Zhipu from '@lobehub/icons/es/Zhipu/components/Mono'
import ZhipuColor from '@lobehub/icons/es/Zhipu/components/Color'
import Minimax from '@lobehub/icons/es/Minimax/components/Mono'
import MinimaxColor from '@lobehub/icons/es/Minimax/components/Color'
import Bailian from '@lobehub/icons/es/Bailian/components/Mono'
import BailianColor from '@lobehub/icons/es/Bailian/components/Color'
import Ideogram from '@lobehub/icons/es/Ideogram/components/Mono'
import Jimeng from '@lobehub/icons/es/Jimeng/components/Mono'
import JimengColor from '@lobehub/icons/es/Jimeng/components/Color'
import Anthropic from '@lobehub/icons/es/Anthropic/components/Mono'
import Azure from '@lobehub/icons/es/Azure/components/Mono'
import AzureColor from '@lobehub/icons/es/Azure/components/Color'
import Claude from '@lobehub/icons/es/Claude/components/Mono'
import ClaudeColor from '@lobehub/icons/es/Claude/components/Color'
import Doubao from '@lobehub/icons/es/Doubao/components/Mono'
import DoubaoColor from '@lobehub/icons/es/Doubao/components/Color'
import Gemini from '@lobehub/icons/es/Gemini/components/Mono'
import GeminiColor from '@lobehub/icons/es/Gemini/components/Color'
import Google from '@lobehub/icons/es/Google/components/Mono'
import GoogleColor from '@lobehub/icons/es/Google/components/Color'
import Grok from '@lobehub/icons/es/Grok/components/Mono'
import OpenAI from '@lobehub/icons/es/OpenAI/components/Mono'
import Qwen from '@lobehub/icons/es/Qwen/components/Mono'
import QwenColor from '@lobehub/icons/es/Qwen/components/Color'
import Volcengine from '@lobehub/icons/es/Volcengine/components/Mono'
import VolcengineColor from '@lobehub/icons/es/Volcengine/components/Color'
import { Clock3, Layers3, Route } from 'lucide-react'

type IconProps = {
  size?: number | string
  className?: string
  style?: CSSProperties
  'aria-hidden'?: boolean | 'true' | 'false'
}

const providerIcons: Record<string, ComponentType<IconProps>> = {
  recraft: Recraft, adobefirefly: AdobeFirefly, firefly: AdobeFirefly,
  flux: Flux, stability: Stability, hunyuan: Hunyuan, zhipu: Zhipu, minimax: Minimax,
  openai: OpenAI,
  gemini: Gemini,
  anthropic: Anthropic,
  claude: Claude,
  google: Google,
  azure: Azure,
  qwen: Qwen,
  grok: Grok,
  seedream: Doubao,
  jimeng: Jimeng,
  doubao: Doubao,
  volcengine: Volcengine,
  wan: Bailian,
  imagen: Google,
  ideogram: Ideogram,
}
const brandIcons: Record<string, ComponentType<IconProps>> = {
  adobefirefly: AdobeFireflyColor,
  firefly: AdobeFireflyColor,
  stability: StabilityColor,
  hunyuan: HunyuanColor,
  zhipu: ZhipuColor,
  minimax: MinimaxColor,
  azure: AzureColor,
  claude: ClaudeColor,
  jimeng: JimengColor,
  wan: BailianColor,
  imagen: GoogleColor,
  gemini: GeminiColor,
  qwen: QwenColor,
  seedream: DoubaoColor,
  doubao: DoubaoColor,
  volcengine: VolcengineColor,
}

/**
 * Brand marks stay in one place so provider identity never leaks into layout
 * code. The default rendering is monochrome; brand mode uses the native
 * multicolour mark supplied by Lobe rather than recolouring the glyph.
 */
export function ProviderIcon({ name, size = 18, className = '', brand = false }: { name: string; size?: number; className?: string; brand?: boolean }) {
  const normalized = name.trim().toLowerCase().replace(/[_-]+/g, ' ')
  const Icon = providerIcons[normalized]
  const fallback = normalized.includes('async') ? Clock3 : normalized.includes('custom') ? Layers3 : Route
  const BrandIcon = brand ? brandIcons[normalized] : undefined
  const Mark = BrandIcon ?? Icon ?? fallback
  return <span className={`m2-provider-icon ${BrandIcon ? 'is-brand' : ''} ${className}`.trim()} data-provider={normalized} aria-label={name} role="img"><Mark size={size} aria-hidden="true" /></span>
}
