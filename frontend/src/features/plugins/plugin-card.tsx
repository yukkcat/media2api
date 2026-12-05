import type { ReactNode } from 'react'
import { ChevronRight, Info, Settings2 } from 'lucide-react'
import { Button } from '@/shared/components/primitives'
import { OverflowMenu, type ResourceAction } from '@/shared/components/resource-actions'
import { ResourceCard } from '@/shared/components/resource-directory'
import { ResourceTable, ResourceTableHeader } from '@/shared/components/resource-table'
import { OverflowDetails } from '@/shared/components/overflow-details'
import { PluginIcon } from '@/shared/components/plugin-icon'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/shared/components/ui/tooltip'
import { ConfigurePluginLink } from './plugin-actions'
import { customPluginIdentity, defaultFamilyVersion, familyVersions, type PluginFamily } from './plugin-families'
import type { PluginIdentity } from './protocol-plugin-data'
import { categoryLabels } from './plugin-labels'
import { availableProviderPlugins, type ProviderPlugin } from '@/shared/domain/plugins'
import type { PluginVersionStatus } from './plugin-version-status'

export { PluginIcon } from '@/shared/components/plugin-icon'

function PluginTooltip({ label, children }: { label: string; children: ReactNode }) {
  return <Tooltip>
    <TooltipTrigger asChild>{children}</TooltipTrigger>
    <TooltipContent side="top">{label}</TooltipContent>
  </Tooltip>
}


export const pluginCapabilityLabels: Record<string, string> = {
  'image.generate': '图片生成',
  'image.edit': '图片编辑',
  'image.stream': '流式输出',
  'image.variation': '图片变体',
  'image.upscale': '图片放大',
  'video.generate': '视频生成',
  cancel: '取消任务',
  'image.job': '图片任务',
  'job.async': '异步任务',
  'artifact.ingress': '图片上传',
  'template.json': 'JSON 映射',
  'artifact.input.v1': '图片输入',
  'artifact.output.v1': '图片输出',
  poll: '任务轮询',
}

const capabilityOrder = Object.keys(pluginCapabilityLabels)

function latestEntriesFor(family: PluginFamily) {
  return defaultFamilyVersion(familyVersions(family))?.entries ?? family.entries
}

function capabilitiesFor(family: PluginFamily) {
  return [...new Set(latestEntriesFor(family).flatMap(entry => entry.manifest.capabilities))].sort((a, b) => {
    const rank = (value: string) => capabilityOrder.includes(value) ? capabilityOrder.indexOf(value) : capabilityOrder.length
    return rank(a) - rank(b)
  })
}

function PluginCapabilities({ family }: { family: PluginFamily }) {
  const capabilities = capabilitiesFor(family)
  return <div className="m2-plugin-card-capabilities" aria-label="主要能力">
    {capabilities.slice(0, 3).map((value, index) => {
      const label = pluginCapabilityLabels[value] ?? value
      return <OverflowDetails key={value} label={label}><span className="m2-plugin-capability">{index > 0 && <span className="m2-plugin-capability-separator" aria-hidden="true"> · </span>}{label}</span></OverflowDetails>
    })}
    {capabilities.length > 3 && <PluginTooltip label={capabilities.slice(3).map(value => pluginCapabilityLabels[value] ?? value).join('、')}><span className="m2-plugin-more" aria-label={`另有 ${capabilities.length - 3} 项能力`}><span aria-hidden="true"> · </span>+{capabilities.length - 3}</span></PluginTooltip>}
    {capabilities.length === 0 && <span className="m2-muted">未声明能力</span>}
  </div>
}

type PluginAction =
  | { kind: 'configure'; entry: ProviderPlugin }
  | { kind: 'manage'; identity: PluginIdentity }
  | { kind: 'select'; label: '配置渠道' }
  | { kind: 'details'; label: '查看版本' | '查看详情' }

function pluginActionsFor(family: PluginFamily): PluginAction[] {
  const versions = familyVersions(family)
  const release = defaultFamilyVersion(versions)
  const providers = availableProviderPlugins((release?.entries ?? family.entries).filter(entry => entry.manifest.key.kind === 'provider'))
  if (providers.length === 1) {
    const actions: PluginAction[] = [{ kind: 'configure', entry: providers[0] }]
    const identity = customPluginIdentity(family, providers[0].manifest.key.version)
    if (identity) actions.push({ kind: 'manage', identity })
    return actions
  }
  if (providers.length > 1) return [{ kind: 'select', label: '配置渠道' }]
  const identity = customPluginIdentity(family, release?.version)
  if (identity) return [{ kind: 'manage', identity }]
  return [{ kind: 'details', label: versions.length > 1 ? '查看版本' : '查看详情' }]
}

function PluginActions({ family, onSelect, onManage, compact = false }: {
  family: PluginFamily
  onSelect: () => void
  onManage: (identity: PluginIdentity) => void
  compact?: boolean
}) {
  const actions = pluginActionsFor(family)
  const managedAction = compact && actions.some(action => action.kind === 'configure')
    ? actions.find(action => action.kind === 'manage')
    : undefined
  const overflowActions: ResourceAction[] = [{ key: 'details', label: '查看协议详情', icon: <Info size={15} />, onSelect }]
  if (managedAction?.kind === 'manage') {
    overflowActions.push({ key: 'manage', label: '管理插件', icon: <Settings2 size={15} />, onSelect: () => onManage(managedAction.identity) })
  }
  const visibleActions = actions.filter(action => action !== managedAction)
  return <div className={`m2-plugin-family-actions${compact ? ' is-compact' : ''}`}>
    {visibleActions.map(action => {
      if (action.kind === 'configure') return <ConfigurePluginLink key={`configure-${action.entry.manifest.key.id}-${action.entry.manifest.key.version}`} entry={action.entry} />
      if (action.kind === 'manage') return <Button key={`manage-${action.identity.id}-${action.identity.version}`} variant="quiet" size="sm" onClick={() => onManage(action.identity)}>管理插件</Button>
      if (action.kind === 'select') return <Button key="select" variant="secondary" size="sm" onClick={onSelect}>{action.label}</Button>
      return <Button key="details" variant="quiet" size="sm" onClick={onSelect}>{action.label}</Button>
    })}
    {compact && <OverflowMenu label={family.name} actions={overflowActions} />}
  </div>
}

function interfaceSummary(family: PluginFamily) {
  const entries = latestEntriesFor(family)
  const summaries = entries.map(entry => {
    const overview = entry.manifest.documentation?.overview
    return ['接口格式', '已接入'].map(name => overview?.find(field => field.name === name)?.value).filter(Boolean).join(' · ')
  })
  // Direction-specific descriptions belong in the detail, not on a shared family card.
  if (summaries[0] && summaries.every(summary => summary === summaries[0])) return summaries[0]
  // A family may expose different client/provider overviews while still
  // having a useful protocol-level summary. Prefer that shared documentation
  // fallback so multi-entry protocols do not render an empty card.
  for (const entry of entries) {
    const fallback = entry.manifest.documentation?.summary || entry.manifest.description
    if (fallback) return fallback
  }
}

function PluginHeading({ family, onSelect, versionStatus }: { family: PluginFamily; onSelect: () => void; versionStatus?: PluginVersionStatus }) {
  const category = family.category ? categoryLabels[family.category] : '未分类'
  const source = family.author ?? (family.entries[0].origin === 'builtin' ? 'Media2API 内置' : '可信扩展')
  const metadata = `${category} · ${source}`
  const accessibleName = versionStatus ? `${family.name}，当前版本 ${versionStatus.current}${versionStatus.updateAvailable ? `，有可用更新 ${versionStatus.available}` : ''}` : family.name
  return <h3 className="m2-plugin-title" aria-label={family.name}><button className="m2-plugin-heading-button" type="button" onClick={onSelect} aria-haspopup="dialog" aria-label={accessibleName}>
    <PluginIcon entry={family.entries[0]} />
    <span className="m2-plugin-card-identity"><OverflowDetails label={family.name} focusable={false}><strong>{family.name}</strong></OverflowDetails><OverflowDetails label={metadata} focusable={false}><span>{category}<span aria-hidden="true"> · </span>{source}</span></OverflowDetails></span>
    {versionStatus && <PluginTooltip label={versionStatus.updateAvailable ? `当前 ${versionStatus.current}，可更新至 ${versionStatus.available}` : `当前版本 ${versionStatus.current}`}><span className="m2-plugin-card-version" aria-label={versionStatus.updateAvailable ? `当前版本 ${versionStatus.current}，可更新至 ${versionStatus.available}` : `当前版本 ${versionStatus.current}`}><span>v{versionStatus.current.replace(/^v/i, '')}</span>{versionStatus.updateAvailable && <span className="m2-plugin-update-dot" aria-hidden="true" />}</span></PluginTooltip>}
    <ChevronRight className="m2-plugin-card-arrow" size={16} aria-hidden="true" />
  </button></h3>
}

type FamilyActionProps = { family: PluginFamily; onSelect: () => void; onManage: (identity: PluginIdentity) => void; versionStatus?: PluginVersionStatus }

function PluginCardShell({ family, onSelect, onManage, versionStatus, children }: FamilyActionProps & { children: ReactNode }) {
  return <ResourceCard role="article" aria-label={family.name} className="m2-plugin-card">
    <PluginHeading family={family} onSelect={onSelect} versionStatus={versionStatus} />
    <div className="m2-plugin-card-body">{children}</div>
    <div className="m2-plugin-card-footer">
      <PluginActions family={family} onSelect={onSelect} onManage={onManage} />
    </div>
  </ResourceCard>
}

function PluginCardBody({ summary, models, family }: { summary?: string; models: { id: string; label: string }[]; family: PluginFamily }) {
  return <>
    <div className="m2-plugin-card-slot m2-plugin-card-summary-slot">
      {summary && <OverflowDetails label={summary}><p className="m2-plugin-card-summary">{summary}</p></OverflowDetails>}
    </div>
    <div className="m2-plugin-card-slot m2-plugin-card-capability-slot"><PluginCapabilities family={family} /></div>
    <div className="m2-plugin-card-slot m2-plugin-card-model-slot">
      {models.length > 0 && <OverflowDetails label={models.map(model => model.label).join(' · ')} overflowTarget=".m2-plugin-model-summary-value"><p className="m2-plugin-model-summary"><span>参考模型</span><span className="m2-plugin-model-summary-value">{models.slice(0, 2).map(model => model.label).join(' · ')}{models.length > 2 ? ` 等 ${models.length} 个` : ''}</span></p></OverflowDetails>}
    </div>
  </>
}

export function PluginCard({ family, onSelect, onManage, versionStatus }: FamilyActionProps) {
  const entries = latestEntriesFor(family)
  const models = [...new Map(entries.flatMap(entry => entry.manifest.documentation?.models ?? []).map(model => [model.id, model])).values()]
  const summary = interfaceSummary(family)
  return <PluginCardShell family={family} onSelect={onSelect} onManage={onManage} versionStatus={versionStatus}>
    <PluginCardBody summary={summary} models={models} family={family} />
  </PluginCardShell>
}

export function PluginList({ families, onSelect, onManage, versionStatuses }: { families: PluginFamily[]; onSelect: (family: PluginFamily) => void; onManage: (identity: PluginIdentity) => void; versionStatuses?: ReadonlyMap<string, PluginVersionStatus | undefined> }) {
  return <ResourceTable label="协议插件列表" className="m2-resource-directory-table m2-plugin-list"><colgroup><col className="m2-plugin-list-name-col" /><col className="m2-plugin-list-capabilities-col" /><col className="m2-plugin-list-actions-col" /></colgroup><ResourceTableHeader cells={[{ key: 'protocol', label: '协议' }, { key: 'capabilities', className: 'm2-plugin-list-capabilities', label: '能力' }, { key: 'actions', className: 'm2-resource-actions-cell', label: '操作' }]} /><tbody>
    {families.map(family => {
      const summary = interfaceSummary(family)
      return <tr key={family.key}>
        <td><PluginHeading family={family} onSelect={() => onSelect(family)} versionStatus={versionStatuses?.get(family.key)} />{summary && <OverflowDetails label={summary}><p className="m2-plugin-card-summary">{summary}</p></OverflowDetails>}</td>
        <td className="m2-plugin-list-capabilities"><PluginCapabilities family={family} /></td>
        <td className="m2-resource-actions-cell"><PluginActions family={family} onSelect={() => onSelect(family)} onManage={onManage} compact /></td>
      </tr>
    })}
  </tbody></ResourceTable>
}
