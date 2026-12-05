import { Select, TextInput } from '@/shared/components/primitives'
import type { ImageRule } from './image-rules'
import geometry from '../../../../sdk/imagecontract/geometry-rules.json'

const profile = { profile: geometry.profile, version: geometry.version }
export const ruleFields: { path: ImageRule['path']; label: string; value: unknown }[] = [
  { path: 'output.geometry', label: '尺寸与比例', value: { mode: 'constrained', ratio_label: { ...profile, value: '3:2' }, resolution: { ...profile, value: '2K' } } },
  { path: 'generation.negative_prompt', label: '反向提示词', value: '' },
  { path: 'generation.seed', label: '随机种子', value: { mode: 'fixed', value: '42' } },
  { path: 'generation.quality', label: '生成质量', value: { profile: 'openai.images.quality', version: '1.0.0', value: 'high' } },
  { path: 'output.media_type', label: '图片格式', value: 'image/png' },
  { path: 'output.background', label: '背景', value: 'transparent' },
]
type Geometry = { mode: string; pixels?: { width: number; height: number }; ratio_label?: { profile: string; version: string; value: string }; resolution?: { profile: string; version: string; value: string } }
const options = (values: string[]) => values.map(value => ({ value, label: value }))
export function ImageRuleValue({ rule, onChange }: { rule: ImageRule; onChange: (value: unknown) => void }) {
  const field = ruleFields.find(field => field.path === rule.path)!
  if (!rule.value || typeof rule.value !== 'object') {
    if (['output.geometry', 'generation.seed', 'generation.quality'].includes(rule.path)) return <span className="m2-rules-help">请在 JSON 中填写有效参数值</span>
  }
  if (rule.path === 'output.geometry') {
    const value = rule.value as Geometry
    if ((value.pixels && (typeof value.pixels.width !== 'number' || typeof value.pixels.height !== 'number')) || (value.ratio_label && typeof value.ratio_label.value !== 'string') || (value.resolution && typeof value.resolution.value !== 'string')) return <span className="m2-rules-help">请在 JSON 中填写有效尺寸</span>
    const kind = value.mode === 'auto' ? 'auto' : value.pixels ? 'pixels' : 'ratio'
    if (value.mode !== 'auto' && value.mode !== 'constrained') return <span className="m2-rules-help">自定义值，请在 JSON 中编辑</span>
    return <div className="m2-rule-value-stack">
      <Select aria-label="尺寸设置方式" value={kind} options={[{ value: 'ratio', label: '比例与分辨率' }, { value: 'pixels', label: '像素尺寸' }, { value: 'auto', label: '自动' }]} onValueChange={kind => onChange(kind === 'auto' ? { mode: 'auto' } : kind === 'pixels' ? { mode: 'constrained', pixels: { width: 1024, height: 1024 } } : field.value)} />
      {kind === 'pixels' && <div className="m2-rule-value-pair"><TextInput type="number" min={1} step={1} aria-label="图片宽度" value={value.pixels?.width ?? ''} onChange={event => onChange({ ...value, pixels: { ...value.pixels, width: Number(event.target.value) } })} /><span>×</span><TextInput type="number" min={1} step={1} aria-label="图片高度" value={value.pixels?.height ?? ''} onChange={event => onChange({ ...value, pixels: { ...value.pixels, height: Number(event.target.value) } })} /></div>}
      {kind === 'ratio' && <div className="m2-rule-value-pair">
        <Select aria-label="图片比例" value={value.ratio_label?.value ?? 'unspecified'} options={[{ value: 'unspecified', label: '不指定比例' }, ...options([...new Set([...geometry.ratios.map(item => item.value), ...(value.ratio_label ? [value.ratio_label.value] : [])])])]} onValueChange={ratio => { const next = { ...value }; if (ratio === 'unspecified') delete next.ratio_label; else next.ratio_label = { ...profile, value: ratio }; onChange(next) }} />
        <Select aria-label="图片分辨率" value={value.resolution?.value ?? 'unspecified'} options={[{ value: 'unspecified', label: '不指定分辨率' }, ...options([...new Set([...geometry.resolutions.map(item => item.value), ...(value.resolution ? [value.resolution.value] : [])])])]} onValueChange={resolution => { const next = { ...value }; if (resolution === 'unspecified') delete next.resolution; else next.resolution = { ...profile, value: resolution }; onChange(next) }} />
      </div>}
    </div>
  }
  if (rule.path === 'generation.seed') {
    const value = rule.value as { mode: string; value?: string }
    if (!['auto', 'fixed'].includes(value.mode) || (value.value !== undefined && typeof value.value !== 'string')) return <span className="m2-rules-help">请在 JSON 中填写有效种子</span>
    return <div className="m2-rule-value-stack"><Select aria-label="随机种子方式" value={value.mode} options={[{ value: 'auto', label: '随机' }, { value: 'fixed', label: '固定种子' }]} onValueChange={mode => onChange(mode === 'auto' ? { mode } : { mode, value: '42' })} />{value.mode === 'fixed' && <TextInput aria-label="固定随机种子" inputMode="numeric" value={value.value ?? ''} onChange={event => onChange({ ...value, value: event.target.value })} />}</div>
  }
  if (rule.path === 'generation.quality') {
    const value = rule.value as { profile: string; version: string; value: string }
    if (typeof value.value !== 'string') return <span className="m2-rules-help">请在 JSON 中填写有效质量档位</span>
    if (value.profile !== 'openai.images.quality') return <span className="m2-rules-help">{value.value}（自定义档位，在 JSON 中编辑）</span>
    return <Select aria-label="生成质量值" value={value.value} options={options(['auto', 'low', 'medium', 'high', 'xhigh', 'max'])} onValueChange={quality => onChange({ ...value, value: quality })} />
  }
  if (rule.path === 'output.media_type' || rule.path === 'output.background') {
    const values = rule.path === 'output.media_type' ? ['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml'] : ['auto', 'transparent', 'opaque']
    return <Select aria-label={`${field.label}值`} value={String(rule.value)} options={options([...new Set([...values, String(rule.value)])])} onValueChange={onChange} />
  }
  return <TextInput aria-label={`${field.label}值`} value={String(rule.value)} onChange={event => onChange(event.target.value)} />
}
