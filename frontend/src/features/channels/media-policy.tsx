import { useId } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useOperatorSession } from '@/app/session'
import { Button, Field, Select, TextInput } from '@/shared/ui'
import type { components } from '@/shared/api/generated'
import type { Channel } from '@/shared/domain/channels'
import { maxOutputRetentionHours, onDemandHint, outputSaveOptions, validOutputRetention } from '@/shared/domain/output-save'
import { ChannelDraft, useChannelBusy, useChannelSave } from './workspace'
import { PolicyFeedback, PolicyLoading, useChannelPolicy, usePolicyDraft, type ChannelPolicy } from './policy-draft'
import { PolicySection } from './policy-section'

type MediaPolicy = components['schemas']['ChannelMediaPolicy']
type SystemSettings = components['schemas']['SystemSettings']
const select = (value: ChannelPolicy): MediaPolicy => value.policy.media
const choices = (items: [string, string][]) => items.map(([value, label]) => ({ value, label }))
export function ChannelMediaPolicy({ channel, active }: { channel: Channel; active: boolean }) {
  const query = useChannelPolicy(channel)
  if (!query.data) return <PolicyLoading query={query} />
  return <MediaEditor query={query} active={active} />
}
function MediaEditor({ query, active }: { query: ReturnType<typeof useChannelPolicy>; active: boolean }) {
  const { api, sessionId } = useOperatorSession()
  const submit = useChannelSave(), workspaceBusy = useChannelBusy()
  const formID = useId(), editor = usePolicyDraft(query, select), media = editor.draft
  const defaults = useQuery({
    queryKey: ['channel-media-defaults', sessionId], enabled: active, retry: false, refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const settings = await api!.get<SystemSettings>('/operator/v1/system-settings', signal)
      if (!['LOCAL', 'PROFILE'].includes(settings.storage_mode)) throw new Error('系统存储配置不完整。')
      const storageMode = settings.storage_mode === 'PROFILE' ? 'S3' : 'LOCAL'
      return {
        storageMode,
        saveMode: settings.output_save_mode,
        retentionHours: settings.output_retention_hours,
        storageProfiles: settings.storage_profiles ?? [],
        defaultStorageProfile: settings.default_storage_profile_id,
        imageCountMode: settings.image_count_mode,
        defaultImageCount: settings.default_image_count,
        maxImageCount: settings.max_image_count,
        localCountLimit: settings.local_count_limit,
        outputFormatMode: settings.output_format_mode,
        defaultOutputFormat: settings.default_output_format,
        responseFormatMode: settings.response_format_mode,
        responseDeliveryPolicy: settings.response_delivery_policy,
      }
    },
  })
  function change<K extends keyof MediaPolicy>(key: K, value: MediaPolicy[K]) { editor.change({ ...media, [key]: value }) }
  const inherit = ['INHERIT', '使用系统设置'] as [string, string]
  const countMode = media.count_mode || 'INHERIT'
  const outputMode = media.output_format_mode || 'INHERIT'
  const responseMode = media.response_format_mode || 'INHERIT'
  const saveMode = media.output_save_mode || 'INHERIT'
  const effectiveSaveMode = saveMode === 'INHERIT' ? defaults.data?.saveMode : saveMode
  function changeSaveMode(value: NonNullable<MediaPolicy['output_save_mode']>) {
    const next = { ...media }
    if (value === 'INHERIT') delete next.output_save_mode
    else next.output_save_mode = value
    editor.change(next)
  }
  const effectiveCountMode = countMode === 'INHERIT' ? defaults.data?.imageCountMode : countMode
  const effectiveOutputMode = outputMode === 'INHERIT' ? defaults.data?.outputFormatMode : outputMode
  const effectiveResponseMode = responseMode === 'INHERIT' ? defaults.data?.responseFormatMode : responseMode
  const inheritsStorage = !media.storage || media.storage === 'INHERIT'
  const effectiveStorage = inheritsStorage ? defaults.data?.storageMode : media.storage
  const storageChoices: [string, string][] = [inherit, ['LOCAL', '本地存储']]
  if (defaults.data?.defaultStorageProfile || (defaults.data?.storageMode === 'S3' && !defaults.data.storageProfiles.length) || (media.storage === 'S3' && !media.storage_profile_id)) storageChoices.push(['S3', '云存储'])
  for (const profile of defaults.data?.storageProfiles ?? []) storageChoices.push([`PROFILE:${profile.id}`, profile.name])
  if (media.storage_profile_id && !storageChoices.some(([key]) => key === `PROFILE:${media.storage_profile_id}`)) storageChoices.push([`PROFILE:${media.storage_profile_id}`, '当前云存储（配置不可用）'])
  function changeStorage(value: string) {
    const next = { ...media }
    if (value.startsWith('PROFILE:')) {
      next.storage = 'S3'
      next.storage_profile_id = value.slice('PROFILE:'.length)
    } else {
      next.storage = value as MediaPolicy['storage']
      delete next.storage_profile_id
    }
    editor.change(next)
  }
  const outputFormatLabel = (value?: string) => value === 'PNG' ? 'PNG' : value === 'JPEG' ? 'JPEG' : value === 'WEBP' ? 'WebP' : '按请求决定（未指定时保留上游）'
  const inheritedOutputFormat = defaults.data?.outputFormatMode === 'LOCAL'
    ? outputFormatLabel(defaults.data.defaultOutputFormat)
    : '按请求决定（未指定时保留上游）'
  const deliveryLabel = (value?: string) => ({
    REQUEST: '按客户端请求', DEFAULT_URL: '默认 URL', DEFAULT_BASE64: '默认 Base64', FORCE_URL: '强制 URL', FORCE_BASE64: '强制 Base64',
  } as Record<string, string>)[value || ''] || '按客户端请求'
  const inheritedDelivery = defaults.data?.responseFormatMode === 'LOCAL'
    ? deliveryLabel(defaults.data.responseDeliveryPolicy)
    : '按客户端请求'
  return <section className="m2-channel-policy m2-channel-media-policy" aria-label="渠道媒体处理">
    <ChannelDraft tab="media" dirty={editor.dirty} busy={editor.busy} blocked={editor.locked} prepare={() => editor.prepare(draft => {
      for (const [label, value] of [['默认图片数量', draft.default_image_count], ['最大图片数量', draft.max_image_count], ['本地数量上限', draft.local_count_limit]] as const) {
        if (value !== undefined && value !== 0 && (!Number.isInteger(value) || value < 1 || value > 100)) throw new Error(`${label}应为 1–100 的整数，留空表示跟随系统。`)
      }
      if (draft.default_image_count && draft.max_image_count && draft.max_image_count < draft.default_image_count) throw new Error('最大图片数量不能小于默认图片数量。')
      if (draft.output_retention_hours != null && !validOutputRetention(draft.output_retention_hours)) throw new Error('图片保留时间应为 0–87600 的整数，留空表示跟随系统。')
      const next = { ...draft }
      delete next.reference_transport
      delete next.reference_conversion
      delete next.reference_format
      return { media: next }
    })} />
    <form id={formID} onSubmit={event => { event.preventDefault(); void submit() }}>
      <fieldset className="m2-policy-fields" disabled={workspaceBusy || editor.busy || editor.locked}>
        <PolicySection title="参数处理" description="单个渠道单独指定时优先于系统设置；选「跟随系统」则继承系统默认规则。">
          <div className="m2-channel-connection-grid">
            <Field label="图片数量处理" hint="跟随上游原生时上游实际出几张就返回几张；本地处理时由网关自动循环调用凑够目标张数。"><Select aria-label="图片数量处理" value={countMode} options={choices([['INHERIT', '跟随系统'], ['NATIVE', '跟随上游原生'], ['LOCAL', 'Media2API 本地处理']])} onValueChange={value => change('count_mode', value as MediaPolicy['count_mode'])} /></Field>
            {effectiveCountMode === 'LOCAL' && <>
              <Field label="默认图片数量" hint={`留空跟随系统（${defaults.data?.defaultImageCount ?? '读取中'}）；客户端未传 n 时使用。`}><TextInput aria-label="默认图片数量" type="number" min={1} max={100} step={1} value={media.default_image_count || ''} placeholder={String(defaults.data?.defaultImageCount ?? '')} onChange={event => change('default_image_count', Number(event.target.value))} /></Field>
              <Field label="最大图片数量" hint={`留空跟随系统（${defaults.data?.maxImageCount ?? '读取中'}）；单次请求允许的最大目标张数。`}><TextInput aria-label="最大图片数量" type="number" min={1} max={100} step={1} value={media.max_image_count || ''} placeholder={String(defaults.data?.maxImageCount ?? '')} onChange={event => change('max_image_count', Number(event.target.value))} /></Field>
              <Field label="本地数量上限" hint={`留空跟随系统（${defaults.data?.localCountLimit ?? '读取中'}）；网关自动循环补齐的最高张数上限。`}><TextInput aria-label="本地数量上限" type="number" min={1} max={100} step={1} value={media.local_count_limit || ''} placeholder={String(defaults.data?.localCountLimit ?? '')} onChange={event => change('local_count_limit', Number(event.target.value))} /></Field>
            </>}
            <Field label="图片格式处理" hint="跟随上游原生时不做图片重编码，原样交付上游格式；本地处理时由网关在本地转换为指定编码。"><Select aria-label="图片格式处理" value={outputMode} options={choices([['INHERIT', '跟随系统'], ['NATIVE', '跟随上游原生'], ['LOCAL', 'Media2API 本地处理']])} onValueChange={value => change('output_format_mode', value as MediaPolicy['output_format_mode'])} /></Field>
            {effectiveOutputMode === 'LOCAL' && <Field label="本地输出格式" hint="留空跟随系统；选「按请求决定」时按客户端传的 output_format 转码，选具体格式则强制覆盖本渠道。"><Select aria-label="本地输出格式" value={media.output_format || 'INHERIT'} options={choices([['INHERIT', `跟随系统（${inheritedOutputFormat}）`], ['REQUEST', '按请求决定'], ['NONE', '保留上游格式'], ['PNG', 'PNG'], ['JPEG', 'JPEG'], ['WEBP', 'WebP']])} onValueChange={value => change('output_format', value as MediaPolicy['output_format'])} /></Field>}
            <Field label="响应格式处理" hint="遵循协议原生时按客户端协议与传参返回（一致则直接直通）；本地处理时由本渠道统一指定或强制覆盖 URL / Base64。"><Select aria-label="响应格式处理" value={responseMode} options={choices([['INHERIT', '跟随系统'], ['NATIVE', '遵循协议原生'], ['LOCAL', 'Media2API 本地处理']])} onValueChange={value => change('response_format_mode', value as MediaPolicy['response_format_mode'])} /></Field>
            {effectiveResponseMode === 'LOCAL' && <Field label="本地默认返回方式" hint="留空跟随系统；「强制」模式会无视客户端传的 response_format 统一返回指定格式。"><Select aria-label="本地默认返回方式" value={media.delivery || 'INHERIT'} options={choices([['INHERIT', `跟随系统（${inheritedDelivery}）`], ['REQUEST', '按客户端请求'], ['DEFAULT_URL', '默认返回 URL'], ['DEFAULT_BASE64', '默认返回 Base64'], ['FORCE_URL', '强制返回 URL'], ['FORCE_BASE64', '强制返回 Base64']])} onValueChange={value => change('delivery', value as MediaPolicy['delivery'])} /></Field>}
          </div>
          {defaults.isError && <div className="m2-policy-defaults-error" role="alert"><span>未能读取系统参数默认值，跟随系统的值暂不可见。</span><Button type="button" size="sm" variant="quiet" disabled={defaults.isFetching} onClick={() => void defaults.refetch()}>重新读取</Button></div>}
        </PolicySection>
        <PolicySection title="存储设置">
          <Field label="保存方式" hint={effectiveSaveMode === 'ON_DEMAND' ? onDemandHint : '此设置仅影响通过本渠道执行的新任务。'}>
            <Select aria-label="保存方式" value={saveMode} options={[{ value: 'INHERIT', label: '跟随系统' }, ...outputSaveOptions]} onValueChange={value => changeSaveMode(value as NonNullable<MediaPolicy['output_save_mode']>)} />
            {saveMode === 'INHERIT' && defaults.data && <small>系统当前使用{outputSaveOptions.find(option => option.value === effectiveSaveMode)?.label}。</small>}
          </Field>
          <Field label="图片保留时间（小时）" hint="留空跟随系统，填 0 表示不自动删除。">
            <TextInput aria-label="图片保留时间（小时）" type="number" min={0} max={maxOutputRetentionHours} step={1} value={media.output_retention_hours ?? ''} placeholder={String(defaults.data?.retentionHours ?? '')} onChange={event => change('output_retention_hours', event.target.value === '' ? undefined : Number(event.target.value))} />
          </Field>
          <Field label="结果存储">
            <Select aria-label="结果存储" value={media.storage === 'S3' && media.storage_profile_id ? `PROFILE:${media.storage_profile_id}` : media.storage || 'INHERIT'} options={choices(storageChoices)} onValueChange={changeStorage} />
            <small>{inheritsStorage && effectiveStorage ? `系统当前使用${effectiveStorage === 'S3' ? '云存储' : '本地存储'}。` : '云存储连接参数在系统设置中配置。'}</small>
          </Field>
        </PolicySection>
      </fieldset>
    </form>
    <PolicyFeedback {...editor} busy={workspaceBusy || editor.busy} />
  </section>
}
