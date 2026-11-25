import type { ReactNode } from 'react'
import type { PluginDescriptor } from '@/shared/api/types'
import { Disclosure } from '@/shared/components/disclosure'
import { ReferenceLink } from './doc-primitives'
import { pluginCapabilityLabels } from './plugin-card'
import { substitute } from '@/shared/domain/plugin-documentation'
import type { DocModel } from '@/shared/domain/plugin-documentation-types'
import { categoryLabels } from './plugin-labels'

function OverviewRow({ label, children }: { label: string; children: ReactNode }) {
  return <div className="m2-plugin-property"><dt>{label}</dt><dd>{children}</dd></div>
}

export function PluginOverview({ entry, model, provider }: { entry: PluginDescriptor; model?: DocModel; provider?: PluginDescriptor }) {
  const { manifest, origin, routes } = entry
  const provider_binding = provider?.provider_binding ?? entry.provider_binding
  const doc = manifest.documentation
  const lifecycleLabel = manifest.lifecycle === 'published' ? '已发布' : manifest.lifecycle === 'draft' ? '草稿' : '已退役'
  return <div className="m2-plugin-overview">
    <dl className="m2-plugin-properties" aria-label="插件信息">
      <OverviewRow label="插件 ID"><code>{manifest.protocol_family?.id ?? manifest.key.id}</code></OverviewRow>
      <OverviewRow label="插件版本"><div className="m2-plugin-property-inline"><code>{manifest.key.version}</code><span className={`m2-plugin-lifecycle is-${manifest.lifecycle}`}>{lifecycleLabel}</span></div></OverviewRow>
      <OverviewRow label="协议分类">{manifest.protocol_family ? categoryLabels[manifest.protocol_family.category] : '未分类'}</OverviewRow>
      {manifest.protocol_family && <OverviewRow label="插件作者">{manifest.protocol_family.author}</OverviewRow>}
      <OverviewRow label="交付方式">{entry.package_id ? '协议包' : origin === 'builtin' ? '随应用内置' : origin === 'custom' ? '自定义插件' : '可信扩展'}</OverviewRow>
    </dl>
    {!!(doc?.overview.length || manifest.capabilities.length) && <dl className="m2-plugin-properties">
      {doc?.overview.map(field => <OverviewRow key={field.name} label={field.name}>{substitute(field.value, model)}</OverviewRow>)}
      {manifest.capabilities.length > 0 && <OverviewRow label="声明能力"><div className="m2-plugin-meta">{manifest.capabilities.map(item => pluginCapabilityLabels[item] ?? item).join(' · ')}</div></OverviewRow>}
    </dl>}
    {!!doc?.links?.length && <dl className="m2-plugin-properties" aria-label="参考资料"><OverviewRow label="参考资料"><div className="m2-plugin-sources">{doc.links.map(link => <ReferenceLink key={link.url + link.label} href={link.url}>{link.label}</ReferenceLink>)}</div></OverviewRow></dl>}
    <div className="m2-plugin-overview-disclosures">
      {!!doc?.models.length && <Disclosure title="模型目录"><ul className="m2-plugin-model-catalog">{doc.models.map(item => <li key={item.id}>{item.label !== item.id && <span>{item.label}</span>}<code>{item.id}</code></li>)}</ul></Disclosure>}
      <Disclosure title="技术元数据">
        <dl className="m2-plugin-properties">
          <OverviewRow label="API 版本"><code>{manifest.api_version}</code></OverviewRow>
          <OverviewRow label="Schema 版本"><code>{manifest.schema_version}</code></OverviewRow>
          {entry.package_id && <OverviewRow label="协议包 ID"><code>{entry.package_id}</code></OverviewRow>}
          {entry.execution_key && <><OverviewRow label="执行器 ID"><code>{entry.execution_key.id}</code></OverviewRow><OverviewRow label="执行器版本"><code>{entry.execution_key.version}</code></OverviewRow></>}
          {provider_binding && <><OverviewRow label="渠道协议">{provider_binding.protocol}</OverviewRow><OverviewRow label="适配版本"><code>{provider_binding.adapter_revision}</code></OverviewRow></>}
          {provider_binding?.template_revision && <OverviewRow label="运行版本"><code>{provider_binding.template_revision}</code></OverviewRow>}
          {manifest.capabilities.length > 0 && <OverviewRow label="能力标识"><code className="m2-plugin-capability-ids">{manifest.capabilities.join(' · ')}</code></OverviewRow>}
          {routes.length > 0 && <OverviewRow label="挂载前缀 / 模式"><div className="m2-plugin-routes">{routes.map(route => <code key={route}>{route}</code>)}</div></OverviewRow>}
        </dl>
      </Disclosure>
    </div>
    {!doc && <p className="m2-support-note">此版本未提供接口文档和调用示例。</p>}
  </div>
}
