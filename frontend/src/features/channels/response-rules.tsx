import { useId } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import type { components } from '@/shared/api/generated'
import { Button, Field, IconButton, Select, TextInput } from '@/shared/ui'
import { Switch } from '@/shared/components/switch'
import { ChannelDraft, useChannelBusy, useChannelSave } from './workspace'
import type { Channel } from '@/shared/domain/channels'
import { validateResponseRules, type Rules } from './response-rules-data'
import { PolicyFeedback, PolicyLoading, useChannelPolicy, usePolicyDraft, type ChannelPolicy } from './policy-draft'
import { PolicySection } from './policy-section'

type Errors = components['schemas']['ChannelErrorPolicy']
type ErrorRule = components['schemas']['ChannelErrorRule']
type Draft = { errors: Errors; rules: (Omit<ErrorRule, 'public_status'> & { public_status: string })[]; statistics: Rules }
const select = (value: ChannelPolicy): Draft => ({ errors: {}, rules: (value.policy.errors.rules ?? []).map(rule => ({ ...rule, public_status: String(rule.public_status) })), statistics: value.response_rules.rules })
const pluginRules: Rules = { mode: 'plugin', success_codes: '', failure_codes: '' }
function validStatusExpression(value: string) {
  if (!value.trim()) return false
  return value.split(',').every(part => {
    const match = /^\s*(\d{3})\s*(?:-\s*(\d{3})\s*)?$/.exec(part)
    if (!match) return false
    const first = Number(match[1]), last = Number(match[2] ?? match[1])
    return first >= 100 && last <= 599 && first <= last
  })
}
function build(draft: Draft, latest: ChannelPolicy) {
  const validation = validateResponseRules(draft.statistics)
  if (validation) throw new Error(validation)
  const rules = draft.rules.map((rule, index) => {
    if (!/^\d{3}$/.test(rule.public_status) || Number(rule.public_status) < 400 || Number(rule.public_status) > 599) throw new Error(`第 ${index + 1} 条规则的对外状态码应为 400–599。`)
    if (!rule.public_message.trim()) throw new Error(`请填写第 ${index + 1} 条规则的对外信息。`)
    if (!rule.upstream_status?.trim() && !rule.message_contains?.trim()) throw new Error(`第 ${index + 1} 条规则需要状态码或错误关键词。`)
    if (rule.upstream_status?.trim() && !validStatusExpression(rule.upstream_status)) throw new Error(`第 ${index + 1} 条规则的上游状态码格式不正确。`)
    return { ...rule, public_status: Number(rule.public_status) }
  })
  return { errors: { rules }, response_rules: draft.statistics, expected_response_rules_version: latest.response_rules.version }
}
export function ChannelResponseRules({ channel }: { channel: Channel; active: boolean }) {
  const query = useChannelPolicy(channel)
  if (!query.data) return <PolicyLoading query={query} />
  return <ErrorsEditor query={query} />
}
function ErrorsEditor({ query }: { query: ReturnType<typeof useChannelPolicy> }) {
  const formID = useId(), editor = usePolicyDraft(query, select), draft = editor.draft
  const submit = useChannelSave(), workspaceBusy = useChannelBusy()
  function replace(index: number, rule: Draft['rules'][number]) { editor.change({ ...draft, rules: draft.rules.map((row, i) => i === index ? rule : row) }) }
  return <section className="m2-channel-policy" aria-label="渠道错误处理">
    <ChannelDraft tab="responses" busy={editor.busy} dirty={editor.dirty} blocked={editor.locked} prepare={() => editor.prepare(build)} />
    <form id={formID} onSubmit={event => { event.preventDefault(); void submit() }}>
      <fieldset className="m2-policy-fields" disabled={workspaceBusy || editor.busy || editor.locked}>
        <PolicySection title="对外错误覆盖" description="修改客户端看到的错误信息，保留原始日志。" action={<Button type="button" size="sm" disabled={draft.rules.length >= 64} onClick={() => editor.change({ ...draft, rules: [...draft.rules, { enabled: true, upstream_status: '502-504', message_contains: '', public_status: '502', public_message: '上游服务暂不可用，请稍后重试。' }] })}><Plus size={14} />添加错误规则</Button>}>
          {draft.rules.length > 0 && <p className="m2-rules-help">从上到下匹配首条规则；状态码与关键词同时填写时须都匹配。</p>}
          {draft.rules.length === 0 ? <div className="m2-policy-empty">未设置错误覆盖</div> : draft.rules.map((rule, index) => <div className="m2-error-rule" key={index}>
            <div className="m2-error-rule-heading"><span>规则 {index + 1}</span><div><Switch label={`启用错误规则 ${index + 1}`} checked={rule.enabled} onChange={enabled => replace(index, { ...rule, enabled })} /><IconButton type="button" label={`删除错误规则 ${index + 1}`} onClick={() => editor.change({ ...draft, rules: draft.rules.filter((_, i) => i !== index) })}><Trash2 size={14} /></IconButton></div></div>
            <div className="m2-channel-connection-grid">
              <Field label="上游状态码"><TextInput aria-label={`规则 ${index + 1} 上游状态码`} value={rule.upstream_status ?? ''} placeholder="502-504" onChange={event => replace(index, { ...rule, upstream_status: event.target.value })} /></Field>
              <Field label="错误关键词"><TextInput aria-label={`规则 ${index + 1} 错误关键词`} value={rule.message_contains ?? ''} placeholder="可留空" onChange={event => replace(index, { ...rule, message_contains: event.target.value })} /></Field>
              <Field label="对外状态码"><TextInput aria-label={`规则 ${index + 1} 对外状态码`} inputMode="numeric" value={rule.public_status} onChange={event => replace(index, { ...rule, public_status: event.target.value })} /></Field>
              <Field label="对外信息"><TextInput aria-label={`规则 ${index + 1} 对外信息`} value={rule.public_message} onChange={event => replace(index, { ...rule, public_message: event.target.value })} /></Field>
            </div>
          </div>)}
        </PolicySection>
        <PolicySection title="统计口径">
          <Field label="成功率统计"><Select aria-label="成功率统计" value={draft.statistics.mode} options={[{ value: 'plugin', label: '跟随协议' }, { value: 'custom', label: '自定义状态码' }]} onValueChange={value => editor.change({ ...draft, statistics: value === 'plugin' ? pluginRules : { mode: 'custom', success_codes: '200-299', failure_codes: '400-599' } })} /><small>异步任务按最终结果统计；202 受理不计为成功。</small></Field>
          {draft.statistics.mode === 'custom' && <div className="m2-channel-connection-grid"><Field label="成功状态码"><TextInput aria-label="成功状态码" value={draft.statistics.success_codes} placeholder="200-299" onChange={event => editor.change({ ...draft, statistics: { ...draft.statistics, success_codes: event.target.value } })} /><small>仅支持 2xx，且须有有效结果。</small></Field><Field label="失败状态码"><TextInput aria-label="失败状态码" value={draft.statistics.failure_codes} placeholder="400-599" onChange={event => editor.change({ ...draft, statistics: { ...draft.statistics, failure_codes: event.target.value } })} /><small>支持逗号和范围；未列入的错误状态码不计入失败。</small></Field></div>}
        </PolicySection>
      </fieldset>
    </form>
    <PolicyFeedback {...editor} busy={workspaceBusy || editor.busy} />
  </section>
}
