import { useId, useState } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import { parse } from 'lossless-json'
import type { components } from '@/shared/api/generated'
import { Button, Field, IconButton, Segmented, Select, TextArea } from '@/shared/ui'
import { ChannelDraft, useChannelBusy, useChannelSave } from './workspace'
import type { Channel } from '@/shared/domain/channels'
import { ImageRuleValue, ruleFields } from './image-rule-values'
import { PolicyFeedback, PolicyLoading, PolicySwitch, pretty, useChannelPolicy, usePolicyDraft, type ChannelPolicy } from './policy-draft'
import { PolicySection } from './policy-section'

export type ImageRule = components['schemas']['ImageParameterRule']
type RequestPolicy = components['schemas']['ChannelRequestPolicy']
type Draft = { request: RequestPolicy; rules: ImageRule[]; rulesText: string; defaults: string; overrides: string; remove: string; headers: string }
const actions = [{ value: 'default', label: '未传时补入' }, { value: 'set', label: '强制覆盖' }, { value: 'remove', label: '移除参数' }]
const objectText = (value: Record<string, unknown> | undefined) => value && Object.keys(value).length ? pretty(value) : ''
const select = (value: ChannelPolicy): Draft => ({ request: value.policy.request, rules: value.image_rules.rules, rulesText: pretty(value.image_rules.rules), defaults: objectText(value.policy.request.body_defaults), overrides: objectText(value.policy.request.body_overrides), remove: (value.policy.request.body_remove ?? []).join('\n'), headers: objectText(value.policy.request.headers) })

function readRules(value: unknown): ImageRule[] {
  if (!Array.isArray(value) || value.length > ruleFields.length) throw new Error('规则应为 JSON 数组，每个参数只能配置一次。')
  const seen = new Set<string>()
  for (const rule of value) {
    if (!rule || typeof rule !== 'object' || !ruleFields.some(field => field.path === rule.path) || seen.has(rule.path) || !['default', 'set', 'remove'].includes(rule.action) || Object.keys(rule).some(key => !['path', 'action', 'value'].includes(key))) throw new Error('请检查参数、处理方式，且不要重复添加同一参数。')
    if (rule.action === 'remove' ? rule.value !== undefined : rule.value === undefined || rule.value === null) throw new Error('补入和覆盖需要填写值；移除参数不能带值。')
    seen.add(rule.path)
  }
  return value as ImageRule[]
}
function readObject(text: string, label: string): Record<string, unknown> {
  if (!text.trim()) return {}
  let value: unknown
  try { value = parse(text) } catch { throw new Error(`${label}的 JSON 格式不正确。`) }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error(`${label}应为 JSON 对象。`)
  return value as Record<string, unknown>
}
function build(draft: Draft, latest: ChannelPolicy) {
  let rules: ImageRule[]
  try { rules = readRules(parse(draft.rulesText)) } catch (cause) { throw new Error(cause instanceof SyntaxError ? '参数规则 JSON 格式不正确，请修改后保存。' : (cause as Error).message) }
  const headers = readObject(draft.headers, '请求头')
  if (Object.values(headers).some(value => typeof value !== 'string')) throw new Error('请求头的值必须是字符串。')
  const remove = draft.remove.split('\n').map(value => value.trim()).filter(Boolean)
  if (remove.some(value => !value.startsWith('/') || value.length < 2 || /~(?![01])/.test(value))) throw new Error('移除字段应为 JSON Pointer，每行一个，例如 /quality。')
  return { request: { ...draft.request, body_defaults: readObject(draft.defaults, '补充缺失字段'), body_overrides: readObject(draft.overrides, '强制设置字段'), body_remove: remove, headers: headers as Record<string, string> }, image_rules: rules, expected_image_rules_version: latest.image_rules.version }
}

export function ChannelImageRules({ channel }: { channel: Channel; active: boolean }) {
  const query = useChannelPolicy(channel)
  if (!query.data) return <PolicyLoading query={query} />
  return <RequestEditor query={query} />
}
function RequestEditor({ query }: { query: ReturnType<typeof useChannelPolicy> }) {
  const formID = useId(), editor = usePolicyDraft(query, select)
  const submit = useChannelSave(), workspaceBusy = useChannelBusy()
  const [mode, setMode] = useState<'form' | 'json'>('form'), [modeError, setModeError] = useState('')
  const draft = editor.draft, rows = draft.rules
  function change(next: Draft) { setModeError(''); editor.change(next) }
  function changeRules(rules: ImageRule[]) { change({ ...draft, rules, rulesText: pretty(rules) }) }
  function replace(index: number, next: ImageRule) { changeRules(rows.map((row, i) => i === index ? next : row)) }
  function switchMode(next: typeof mode) {
    if (next === mode || editor.busy || editor.locked) return
    try {
      if (next === 'form') change({ ...draft, rules: readRules(parse(draft.rulesText)) })
      setMode(next); setModeError('')
    } catch (cause) { setModeError(cause instanceof SyntaxError ? 'JSON 格式不正确，请修改后切换。' : (cause as Error).message) }
  }
  function addRule() {
    try {
      const rules = mode === 'json' ? readRules(parse(draft.rulesText)) : rows
      const field = ruleFields.find(field => !rules.some(row => row.path === field.path))
      if (!field) { setModeError('所有图片参数均已配置，可直接修改现有规则。'); return }
      changeRules([...rules, { path: field.path, action: 'default', value: field.value }])
    } catch (cause) { setModeError(cause instanceof SyntaxError ? 'JSON 格式不正确，请修改后添加规则。' : (cause as Error).message) }
  }
  function request(key: keyof RequestPolicy, value: boolean) { change({ ...draft, request: { ...draft.request, [key]: value } }) }
  return <section className="m2-channel-policy" aria-label="渠道请求规则">
    <ChannelDraft tab="rules" busy={editor.busy} dirty={editor.dirty} blocked={editor.locked} prepare={() => editor.prepare(build)} />
    <form id={formID} onSubmit={event => { event.preventDefault(); void submit() }}>
      <fieldset disabled={workspaceBusy || editor.busy || editor.locked} className="m2-policy-fields">
        <PolicySection title="参数透传">
          <PolicySwitch label="同协议参数透传" checked={!!draft.request.passthrough} onChange={value => request('passthrough', value)} hint="上下游协议相同时保留额外参数；跨协议仍按插件转换。" />
        </PolicySection>
        <PolicySection title="通用图片参数" description="设置尺寸、质量等常用参数，由插件转换为上游格式；其他字段可在下方配置。">
          <div className="m2-policy-section-header">
            <div className="m2-channel-toolbar-primary"><Segmented size="sm" ariaLabel="规则编辑方式" value={mode} onChange={value => switchMode(value as typeof mode)} options={[{ value: 'form', label: '表单' }, { value: 'json', label: 'JSON' }]} /></div>
            <div className="m2-channel-toolbar-secondary"><Button size="sm" type="button" disabled={mode === 'form' && rows.length >= ruleFields.length} onClick={addRule}><Plus size={14} />添加规则</Button></div>
          </div>
          {mode === 'json' ? <Field label="参数规则 JSON"><TextArea aria-label="参数规则 JSON" rows={8} className="m2-code-input" value={draft.rulesText} spellCheck={false} onChange={event => change({ ...draft, rulesText: event.target.value })} /></Field> : rows.length === 0 ? <div className="m2-policy-empty">未设置参数规则</div> : <div className="m2-rule-table">
            <div className="m2-rule-table-head" aria-hidden="true"><span>参数</span><span>处理方式</span><span>值</span><span /></div>
            {rows.map((row, index) => {
              const field = ruleFields.find(field => field.path === row.path)!
              return <div className="m2-rule-row" key={row.path}>
                <Select aria-label={`第 ${index + 1} 条规则参数`} value={row.path} options={ruleFields.filter(field => field.path === row.path || !rows.some(row => row.path === field.path)).map(field => ({ value: field.path, label: field.label }))} onValueChange={path => { const field = ruleFields.find(field => field.path === path)!; replace(index, { path: field.path, action: row.action, ...(row.action !== 'remove' && { value: field.value }) }) }} />
                <Select aria-label={`${field.label}处理方式`} value={row.action} options={actions} onValueChange={value => replace(index, { path: row.path, action: value as ImageRule['action'], ...(value !== 'remove' && { value: row.value ?? field.value }) })} />
                <div className="m2-rule-value">{row.action === 'remove' ? <span className="m2-rules-help">无需填写</span> : <ImageRuleValue rule={row} onChange={value => replace(index, { ...row, value })} />}</div>
                <IconButton type="button" label={`删除${field.label}规则`} onClick={() => changeRules(rows.filter((_, i) => i !== index))}><Trash2 size={14} /></IconButton>
              </div>
            })}
          </div>}
        </PolicySection>
        <PolicySection title="上游请求覆盖">
          <PolicySwitch label="上游请求体规则" checked={!!draft.request.body_enabled} onChange={value => request('body_enabled', value)} hint="按上游字段填写 JSON，在通用图片参数转换后生效。">
          {draft.request.body_enabled && <>
            <div className="m2-channel-connection-grid">
              <Field label="补充缺失字段"><TextArea aria-label="补充缺失字段" aria-describedby={`${formID}-defaults-help`} rows={6} className="m2-code-input" spellCheck={false} placeholder={'{\n  "quality": "high"\n}'} value={draft.defaults} onChange={event => change({ ...draft, defaults: event.target.value })} /><small id={`${formID}-defaults-help`}>上游请求体缺少字段时补充，已有值保持不变。</small></Field>
              <Field label="强制设置字段"><TextArea aria-label="强制设置字段" aria-describedby={`${formID}-overrides-help`} rows={6} className="m2-code-input" spellCheck={false} placeholder={'{\n  "output_compression": 90\n}'} value={draft.overrides} onChange={event => change({ ...draft, overrides: event.target.value })} /><small id={`${formID}-overrides-help`}>有值则替换，无值则添加；优先于上方的图片参数。</small></Field>
            </div>
            <Field label="移除字段"><TextArea aria-label="移除字段" aria-describedby={`${formID}-remove-help`} rows={3} className="m2-code-input" spellCheck={false} placeholder={'/quality\n/generationConfig/temperature'} value={draft.remove} onChange={event => change({ ...draft, remove: event.target.value })} /><small id={`${formID}-remove-help`}>每行一个以 / 开头的字段路径；补充和覆盖完成后再移除。</small></Field>
          </>}
          </PolicySwitch>
          <PolicySwitch label="请求头覆盖" checked={!!draft.request.headers_enabled} onChange={value => request('headers_enabled', value)} hint="提交给上游时添加或替换 HTTP 请求头；认证 Key 使用渠道凭据。">
          {draft.request.headers_enabled && <Field label="请求头 JSON"><TextArea aria-label="请求头 JSON" aria-describedby={`${formID}-headers-help`} rows={5} className="m2-code-input" spellCheck={false} placeholder={'{\n  "X-Custom-Tag": "image-channel"\n}'} value={draft.headers} onChange={event => change({ ...draft, headers: event.target.value })} /><small id={`${formID}-headers-help`}>填写请求头名称和值，值须为字符串；留空不添加。</small></Field>}
          </PolicySwitch>
        </PolicySection>
      </fieldset>
    </form>
    {modeError && <p className="m2-field-error" role="alert">{modeError}</p>}
    <PolicyFeedback {...editor} busy={workspaceBusy || editor.busy} />
  </section>
}
