import { useState } from 'react'
import { Maximize2, Minimize2 } from 'lucide-react'
import type { PluginDescriptor } from '@/shared/api/types'
import { Button, IconButton, Segmented, Select } from '@/shared/components/primitives'
import { ProtocolParameterControl } from '@/shared/components/protocol-parameter-control'
import { Sheet } from '@/shared/components/structure'
import { Disclosure } from '@/shared/components/disclosure'
import { PluginIcon } from '@/shared/components/plugin-icon'
import { PluginOverview } from './plugin-overview'
import { DocMarkdown } from './doc-markdown'
import { ExampleExchange, ReferenceLink } from './doc-primitives'
import type { DocExample, DocField, DocLink, DocModel, DocOperation } from '@/shared/domain/plugin-documentation-types'
import { bindExample, controlError, defaultControls, exampleControls, examplesForModel, fieldsForModel, operationsForModel, substitute } from '@/shared/domain/plugin-documentation'
import { additionalLanguageNotes, type ExampleLanguage } from './example-request'
import { buildExample } from './example-languages'
import { ConfigurePluginLink } from './plugin-actions'
import { PluginConnections } from './plugin-connections'
import { PluginRuntime } from './plugin-runtime'
import { customPluginIdentity, defaultFamilyVersion, familyVersions, type PluginFamily } from './plugin-families'
import type { PluginIdentity } from './protocol-plugin-data'

type DetailProps = { family: PluginFamily; open: boolean; onClose: () => void; onManage: (identity: PluginIdentity) => void }

export function PluginDetail({ family, ...props }: Omit<DetailProps, 'family'> & { family: PluginFamily | null }) {
  return family && <FamilyContent key={family.key} family={family} {...props} />
}

const identity = (entry: PluginDescriptor) => JSON.stringify(entry.manifest.key)

function FamilyContent({ family, open, onClose, onManage }: DetailProps) {
  const versions = familyVersions(family)
  const defaultRelease = defaultFamilyVersion(versions)
  const [version, setVersion] = useState(() => defaultRelease?.version ?? '')
  const [section, setSection] = useState('overview')
  const [expanded, setExpanded] = useState(false)
  const release = versions.find(item => item.version === version) ?? defaultRelease
  const clients = release?.entries.filter(item => item.manifest.key.kind === 'client') ?? []
  const providers = release?.entries.filter(item => item.manifest.key.kind === 'provider') ?? []
  // A public plugin version owns one client and one provider implementation.
  // Keep the kind split internal and never ask the operator to assemble a
  // package from independent direction selectors.
  const client = clients[0]
  const provider = providers[0]
  const entry = client ?? (clients.length === 0 ? provider : undefined)
  const managed = customPluginIdentity(family, release?.version)
  const hasGuide = Boolean(entry?.manifest.documentation?.guide_markdown || provider?.manifest.documentation?.guide_markdown)
  const sheetWidth = expanded
    ? 'min(1440px, calc(100vw - 20px))'
    : (section === 'guide' && hasGuide ? 'min(1160px, calc(100vw - 24px))' : '820px')
  return <Sheet open={open} title={family.name} width={sheetWidth} closeLabel="关闭插件详情" onClose={onClose}
    headerActions={<IconButton className="m2-plugin-expand-toggle" label={expanded ? '收起宽屏视图' : '放大宽屏阅读'} onClick={() => setExpanded(value => !value)}>{expanded ? <Minimize2 size={16} /> : <Maximize2 size={16} />}</IconButton>}
    footer={<div className="m2-plugin-detail-actions">
      {managed && <Button variant="secondary" size="sm" onClick={() => onManage(managed)}>管理插件</Button>}
      {provider && <ConfigurePluginLink entry={provider} />}
    </div>}>
    <div className="m2-plugin-family-content">
      {versions.length > 1 && <label className="m2-plugin-control"><span>插件版本</span><Select aria-label="插件版本" placeholder="选择精确版本" value={release?.version ?? ''} onValueChange={setVersion} options={versions.map(item => ({ value: item.version, label: `${item.version} · ${item.entries[0].manifest.lifecycle === 'published' ? '已发布' : item.entries[0].manifest.lifecycle === 'draft' ? '草稿' : '已停用'}` }))} /></label>}
      {entry ? <DetailContent key={JSON.stringify([identity(entry), provider && identity(provider)])} entry={entry} provider={provider} section={section} onSectionChange={setSection} /> : <p className="m2-support-note" role="status">选择版本后查看文档和配置。</p>}
    </div>
  </Sheet>
}

function DetailContent({ entry, provider, section: requestedSection, onSectionChange }: { entry: PluginDescriptor; provider?: PluginDescriptor; section: string; onSectionChange: (section: string) => void }) {
  const sources = provider && provider !== entry ? [entry, provider] : [entry]
  const [sourceKind, setSourceKind] = useState(entry.manifest.key.kind)
  const source = sources.find(item => item.manifest.key.kind === sourceKind) ?? entry
  const doc = source.manifest.documentation
  const differentDocumentation = sources.length > 1 && JSON.stringify(sources[0].manifest.documentation) !== JSON.stringify(sources[1].manifest.documentation)
  const sections = [
    { value: 'overview', label: '概览' },
    ...(sources.some(item => item.manifest.documentation?.guide_markdown) ? [{ value: 'guide', label: '模型说明' }] : []),
    ...(provider?.provider_binding ? [{ value: 'connections', label: '关联配置' }] : []),
    ...(sources.some(item => item.manifest.documentation?.operations.length) ? [{ value: 'interface', label: '接口文档' }] : []),
    ...(sources.some(item => item.manifest.documentation?.examples.length) ? [{ value: 'examples', label: '调用示例' }] : []),
    { value: 'runtime', label: '节点状态' },
  ]
  const section = sections.some(item => item.value === requestedSection) ? requestedSection : 'overview'
  const readingDocumentation = section === 'overview' || section === 'guide' || section === 'interface' || section === 'examples'
  return <div className="m2-plugin-detail">
    <div className="m2-plugin-doc-summary"><PluginIcon entry={entry} /><p>{doc?.summary ?? source.manifest.description ?? '已注册协议插件'}</p></div>
    <Segmented value={section} onChange={onSectionChange} options={sections} ariaLabel="插件详情内容" />
    {readingDocumentation && differentDocumentation && <label className="m2-plugin-control"><span>文档用途</span><Select aria-label="文档用途" value={source.manifest.key.kind} onValueChange={value => setSourceKind(value as typeof sourceKind)} options={sources.map(item => ({ value: item.manifest.key.kind, label: item.manifest.key.kind === 'client' ? '平台调用文档' : '上游接口文档', icon: <PluginIcon entry={item} size={21} /> }))} /></label>}
    <section className="m2-plugin-detail-content" aria-label={sections.find(item => item.value === section)?.label}>
      {readingDocumentation && <DocumentationContent key={identity(source)} entry={source} provider={provider} section={section} />}
      {section === 'connections' && provider && <PluginConnections entry={provider} />}
      {section === 'runtime' && <PluginRuntime entries={sources} />}
    </section>
  </div>
}

function DocumentationContent({ entry, provider, section }: { entry: PluginDescriptor; provider?: PluginDescriptor; section: string }) {
  const doc = entry.manifest.documentation
  const [modelID, setModelID] = useState(doc?.models[0]?.id)
  const [scenario, setScenario] = useState(doc?.examples[0]?.id ?? '')
  const model = doc?.models.find(item => item.id === modelID)
  if (section === 'overview') return <PluginOverview entry={entry} model={model} provider={provider} />
  if (!doc) return <p className="m2-support-note" role="status">此用途未提供接口文档和调用示例。</p>
  if (section === 'guide') return doc.guide_markdown ? <DocMarkdown markdown={doc.guide_markdown} /> : <p className="m2-support-note" role="status">此用途未提供模型说明文档。</p>
  const operations = operationsForModel(doc, model)
  const examples = examplesForModel(doc, model)
  if (section === 'interface' && !operations.length) return <p className="m2-support-note" role="status">此用途未提供接口文档。</p>
  if (section === 'examples' && !examples.length) return <p className="m2-support-note" role="status">此用途未提供调用示例。</p>
  const activeExample = examples.find(item => item.id === scenario) ?? examples[0]
  return <div className="m2-plugin-doc-body">
    {doc.models.length > 0 && <label className="m2-plugin-control"><span>参考模型</span><Select aria-label="参考模型" value={modelID ?? ''} onValueChange={setModelID} options={doc.models.map(item => ({ value: item.id, label: item.label }))} /></label>}
    {section === 'interface' ? <InterfaceDocs operations={operations} model={model} /> : <Examples key={modelID ?? 'no-model'} examples={examples} example={activeExample} onScenarioChange={setScenario} model={model} />}
  </div>
}

function Fields({ fields, model }: { fields: DocField[]; model?: DocModel }) {
  return <dl className="m2-plugin-parameters">{fieldsForModel(fields, model).map(field => <div key={field.name}><dt>{field.name}</dt><dd>{substitute(field.value, model)}</dd></div>)}</dl>
}
function Sources({ links }: { links?: DocLink[] }) {
  return links?.length ? <div className="m2-plugin-sources">{links.map(link => <ReferenceLink key={link.url + link.label} href={link.url}>{link.label}</ReferenceLink>)}</div> : null
}
function InterfaceDocs({ operations, model }: { operations: DocOperation[]; model?: DocModel }) {
  const [operationID, setOperationID] = useState(operations[0].id)
  const operation = operations.find(item => item.id === operationID) ?? operations[0]
  return <>
    {operations.length > 1 && <Segmented value={operation.id} onChange={setOperationID} options={operations.map(item => ({ value: item.id, label: item.label }))} ariaLabel="接口操作" />}
    <Fields fields={operation.fields} model={model} />
    <Sources links={operation.links} />
  </>
}

function Examples({ examples, example, onScenarioChange, model }: { examples: DocExample[]; example: DocExample; onScenarioChange: (scenario: string) => void; model?: DocModel }) {
  const [language, setLanguage] = useState<ExampleLanguage>('curl')
  const [values, setValues] = useState(() => defaultControls(model))
  const controls = exampleControls(example, model)
  const selectedFormat = values.format ?? values.output_format
  const visibleControls = controls.filter(control => (control.id !== 'frame_count' && control.id !== 'frame_duration_ms') || selectedFormat === 'gif')
  const invalid = controls.some(control => controlError(control, values[control.id]))
  let result
  let requestCode = ''
  let generationFailed = false
  try {
    result = invalid ? undefined : bindExample(example, model, values)
    if (result) requestCode = buildExample(language, result.request, result.response_images)
  }
  catch { generationFailed = true }
  return <>
    <div className="m2-plugin-doc-controls">
      {examples.length > 1 && <label className="m2-plugin-control"><span>示例场景</span><Select aria-label="示例场景" value={example.id} onValueChange={onScenarioChange} options={examples.map(item => ({ value: item.id, label: item.label }))} /></label>}
      {visibleControls.map(control => <ProtocolParameterControl key={control.id} control={control} values={values} onChange={value => setValues(previous => ({ ...previous, [control.id]: value }))} />)}
    </div>
    {example.description && <p className="m2-support-note">{example.description}</p>}
    {result && !generationFailed ? <ExampleExchange request={requestCode} response={JSON.stringify(result.response, null, 2)} language={language} onLanguageChange={setLanguage}
      requestNote={language === 'curl' ? 'Bash / zsh · 替换示例密钥和文件路径后运行。' : language === 'python' ? 'Python 3 · pip install requests；' + (result.response_images ? '保存返回图片。' : '输出响应 JSON。') : additionalLanguageNotes[language]} responseNote={result.response_note} />
      : <p className="m2-plugin-example-pending" role="status">{generationFailed ? '此示例的参数定义有误，请更新插件资料。' : '修正参数后显示请求示例。'}</p>}
    {model?.notes?.length || visibleControls.some(control => control.help) ? <Disclosure title="参数说明">
      {visibleControls.filter(control => control.help).map(control => <p key={control.id}>{control.help}</p>)}
      {model?.notes?.map(note => <p key={note}>{note}</p>)}
    </Disclosure> : null}
  </>
}
