import { useState } from 'react'
import { Segmented, Sheet } from '@/shared/ui'
import { ExampleCode } from './doc-primitives'
import { ProtocolConversionFlow } from '@/shared/components/protocol-conversion-flow'
import cases from '../../../../docs/examples/image-conversion-cases.json'
import schema from '../../../../sdk/imagecontract/image.schema.json'
import geometryRules from '../../../../sdk/imagecontract/geometry-rules.json'
import './plugins.css'

const requestVersion = schema.$defs.request.properties.schema_version.const
const resultVersion = schema.$defs.result.properties.schema_version.const
const requestExample = {
  schema_version: requestVersion, kind: 'image', operation: 'generate', model: 'image-demo',
  messages: [{ role: 'user', parts: [{ type: 'text', text: '画一只橘猫' }] }],
  output: {
    count: { mode: 'exact', value: 1 },
    geometry: {
      mode: 'constrained', original_pixels: { width: 1536, height: 1024 },
      ratio_label: { profile: geometryRules.profile, version: geometryRules.version, value: '3:2' },
      resolution: { profile: geometryRules.profile, version: geometryRules.version, value: '1K' },
    },
  },
}
const resultExample = {
  schema_version: resultVersion, kind: 'image', outcome: 'complete',
  assets: [{ id: 'output1', source: { kind: 'artifact', artifact_id: 'art_output1' }, media_type: 'image/png', pixels: { width: 1024, height: 1024 } }],
  groups: [{ id: 'batch1', kind: 'independent', parts: [{ type: 'image', asset_id: 'output1', role: 'final' }] }],
}

const fields = [
  ['model / operation', '公共模型及生成、编辑、变体或放大操作；具体渠道和模型映射由路由配置决定。'],
  ['messages / parts', '按顺序保存文本与图片，保留消息角色、图文顺序和各 part 的语义。'],
  ['assets / bindings', '素材引用、参考图、风格图、主体图、结构图及蒙版用途；图片文件由素材层存储。'],
  ['generation', '负面提示词、随机种子、质量档位和其他可版本化的生成约束。'],
  ['output', '最终图片数量、尺寸或比例、格式、背景和文本输出要求。'],
  ['extensions / provenance', '已适配的厂商扩展及字段来源；目标协议无法表达的可选字段省略并记录。'],
  ['outcome / groups / issues / usage', '结果状态、有序图文、错误原因、重试标记及用量；辅助图与最终成图分开。'],
]

type SupportCase = typeof cases[number]

function SupportParameters() {
  const [direction, setDirection] = useState<'OPENAI' | 'GEMINI'>('OPENAI')
  const [selected, setSelected] = useState<SupportCase | null>(null)
  const visible = cases.filter(item => item.client_protocol === direction)
  return <section className="m2-template-manager" aria-label="图片转换支持表">
    <p className="m2-support-note">这里展示已接入图片中间态的跨协议参数边界。入站插件解析下游请求，目标插件按能力编码上游请求；可选字段无法表达时省略并记录。</p>
    <Segmented ariaLabel="转换方向" value={direction} onChange={value => { setDirection(value as 'OPENAI' | 'GEMINI'); setSelected(null) }} options={[{ value: 'OPENAI', label: 'OpenAI → Gemini' }, { value: 'GEMINI', label: 'Gemini → OpenAI' }]} />
    <ul className="m2-conversion-support-list">{visible.map(item => <li key={item.name}>
      <div><strong>{item.name}</strong><span>{item.compatible ? '可转换' : '无法转换'}</span></div>
      <p>{item.note}</p>
      <button className="m2-button m2-button-quiet m2-button-sm" type="button" onClick={() => setSelected(selected?.name === item.name ? null : item)}>查看请求</button>
    </li>)}</ul>
    {selected && <ExampleCode title={`${selected.name} · 下游请求`} value={JSON.stringify(selected.request, null, 2)} />}
    <section className="m2-template-usage"><h3>省略与拒绝</h3><p>目标协议无法表达的可选字段会省略并记录；必需字段、操作或素材能力不支持时会在执行前拒绝。URL、Base64 和 multipart 只在入口进入 Artifact，传输格式由目标插件按上游能力决定，不属于中间态字段。</p></section>
  </section>
}

export function ImageContractSheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [section, setSection] = useState('structure')
  return <Sheet open={open} onClose={onClose} title="平台图片中间态" description="Media2API 自己定义并版本化的图片语义契约。" closeLabel="关闭平台图片中间态" width="860px">
    <div className="m2-image-contract">
      <p className="m2-support-note">已适配的图片请求由入站插件解析成统一请求中间态，再由上游插件编码。上游响应经解析和素材验证后形成统一结果中间态，最后按原下游协议返回。中间态统一图片语义与校验，不代表所有协议字段都能互转。</p>
      <div className="m2-image-contract-versions"><code>Request · {requestVersion}</code><code>Result · {resultVersion}</code></div>
      <Segmented value={section} onChange={setSection} ariaLabel="中间态内容" options={[{ value: 'structure', label: '结构与范围' }, { value: 'geometry', label: '尺寸规则' }, { value: 'support', label: '支持参数' }, { value: 'request', label: '请求示例' }, { value: 'result', label: '结果示例' }, { value: 'schema', label: 'JSON Schema' }]} />
      {section === 'structure' && <>
        <ProtocolConversionFlow />
        <dl className="m2-image-contract-fields">{fields.map(([name, description]) => <div key={name}><dt><code>{name}</code></dt><dd>{description}</dd></div>)}</dl>
        <section className="m2-image-contract-scope" aria-label="转换范围"><h3>当前实现范围</h3><p>平台当前以已支持的非流式图片生成和编辑为主，素材 Artifact、尺寸近似转换、目标编码和结果回转遵循版本化契约。流式事件、厂商文件 ID 和工具载荷等尚不能由该中间态完整表达的请求保留原生适配路径，不承诺跨协议转换。</p><ul><li>通用字段进入提示词、素材、数量、尺寸等统一字段；已适配的专属参数通过版本化扩展或原生记录保留。目标协议有对应映射时编码，无法表达的可选字段省略并记录，必要能力不支持时拒绝。</li><li>参考图支持文件上传、URL、Data URI 或 Base64 表达，入口会统一成受控素材引用；Provider 不直接消费调用方原始 URL。</li><li>中间态结构由 SDK Schema 和 Validator 校验，版本随应用发布；符合 Schema 不代表任意模型都支持。</li></ul></section>
      </>}
      {section === 'geometry' && <section className="m2-image-contract-scope" aria-label="尺寸近似转换规则"><h3>尺寸 → 比例 + 分辨率档位</h3><p>例如 OpenAI <code>size: 1536x1024</code> → 中间态 <code>3:2 + 1K</code> → Gemini <code>aspectRatio: 3:2, imageSize: 1K</code>。平台转换生成意图，实际支持和成图像素由上游决定。</p><p>先按宽高比选择最接近的比例，再按像素面积选择最接近的档位；并列时按平台规则选择。1K / 2K / 4K 是平台档位，不表示长边固定像素。</p><dl className="m2-image-contract-fields">{geometryRules.ratios.map(ratio => <div key={ratio.value}><dt><code>{ratio.value}</code></dt><dd>{geometryRules.resolutions.map(tier => `${tier.value}：${ratio.width * tier.numerator / tier.denominator}×${ratio.height * tier.numerator / tier.denominator}`).join('；')}</dd></div>)}</dl><p>规则版本 <code>{geometryRules.profile}/{geometryRules.version}</code>，这是平台转换约定，不是模型支持清单。</p></section>}
      {section === 'support' && <SupportParameters />}
      {section === 'request' && <><p className="m2-support-note">单图生成的结构示例，不是实际任务记录；字段缺省与显式设置分别保留。</p><ExampleCode title="平台中间态请求 JSON" value={JSON.stringify(requestExample, null, 2)} /></>}
      {section === 'result' && <><p className="m2-support-note">完成结果的结构示例，不是实际任务记录；图片入库并校验后通过素材 ID 引用。</p><ExampleCode title="平台中间态结果 JSON" value={JSON.stringify(resultExample, null, 2)} /></>}
      {section === 'schema' && <><p className="m2-support-note">完整结构定义直接读取 SDK Schema。符合 Schema 只是结构合法，具体模型能力仍由目标插件声明。</p><ExampleCode title="图片中间态 JSON Schema" value={JSON.stringify(schema, null, 2)} /></>}
    </div>
  </Sheet>
}
