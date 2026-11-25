import { describe, expect, it } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { bindExample, defaultControls, exampleControls, generationExample, parameterModel, readDocumentation } from '../src/shared/domain/plugin-documentation'
import { buildSubmission } from '../src/shared/domain/image-submission'
import { previewRequest } from '../src/features/plugins/image-conversion-preview-data'
import type { PreviewProtocol } from '../src/features/plugins/image-conversion-preview-data'

const input = { model:'public-image', prompt:'画一只橘猫', negativePrompt:'', count:1, delivery:'url' as const }
const doc = (key: keyof typeof fixture) => readDocumentation(fixture[key].manifest.documentation)!
const payload = (value: ReturnType<typeof buildSubmission>['body']) => value.kind === 'multipart' ? value.fields : value

describe('shared image parameters', () => {
  it('every shipped client has an explicit generation example and editable geometry', () => {
    for (const [key, entry] of Object.entries(fixture)) {
      if (!key.startsWith('client/') || !('client_permission' in entry)) continue
      const documentation = readDocumentation(entry.manifest.documentation)!
      const example = generationExample(documentation)!
      expect(example, key).toBeDefined()
      for (const model of documentation.models) {
        expect(exampleControls(example,model).some(control => control.dimensions || control.size_rules || ['size','ratio','resolution'].includes(control.id)),key).toBe(true)
        const request = buildSubmission(entry.client_permission, { ...input, protocolFields:{parameter_model:model.id}, protocolContext:{documentation} })
        expect(JSON.stringify(request.body),key).not.toContain('your-image-host')
      }
    }
  })
  it.each([
    ['jimeng-images','JIMENG_IMAGES',{width:2048,height:1536,force_single:true}],
    ['platform-images','MEDIA2API',{size:'2048x1536'}],
    ['flux-images','FLUX_IMAGES',{width:2048,height:1536}],
    ['hunyuan-images','HUNYUAN_IMAGES',{Resolution:'2048:1536'}],
    ['qwen-native-images','QWEN_NATIVE_IMAGES',{parameters:{size:'2048*1536'}}],
    ['wan-images','WAN_IMAGES',{parameters:{size:'2048*1536'}}],
    ['ideogram-v4-images','IDEOGRAM_V4_IMAGES',{resolution:'2048x1536'}],
    ['recraft-images','RECRAFT_IMAGES',{size:'2048x1536'}],
    ['zhipu-images','ZHIPU_IMAGES',{size:'2048x1536'}],
    ['unified-async','UNIFIED_ASYNC',{output:{width:2048,height:1536}}],
  ] as const)('preserves native geometry types for %s in both documentation directions and execution', (id, protocol, expected) => {
    for (const direction of id === 'platform-images' ? ['client'] : ['client','provider']) {
      const documentation = doc((direction+'/'+id) as keyof typeof fixture)
      const model = documentation.models[0]
      const bound = bindExample(generationExample(documentation)!,model,{...defaultControls(model),size:'2048x1536'})
      expect(bound.request.body.kind==='json' ? bound.request.body.payload : bound.request.body.kind==='multipart' ? bound.request.body.fields : {}).toMatchObject(expected)
    }
    const documentation = doc(('client/'+id) as keyof typeof fixture)
    const fields = {parameter_model:documentation.models[0].id,size:'2048x1536'}
    const request = buildSubmission(protocol,{...input,protocolFields:fields,protocolContext:{documentation}})
    expect(payload(request.body)).toMatchObject(expected)
    if(protocol!=='UNIFIED_ASYNC') expect(JSON.parse(previewRequest(protocol as PreviewProtocol,'generate',input.model,undefined,documentation,fields))).toEqual(payload(request.body))
    if(protocol==='JIMENG_IMAGES') expect(request.body).not.toHaveProperty('image_urls')
  })
  it('MiniMax pixel mode omits the ratio while retaining explicit ratio selection', () => {
    const documentation = doc('client/minimax-images')
    const pixels = buildSubmission('MINIMAX_IMAGES', { ...input, protocolFields: { size: '1536x1024' }, protocolContext: { documentation } })
    expect(payload(pixels.body)).toMatchObject({ width: 1536, height: 1024 })
    expect(payload(pixels.body)).not.toHaveProperty('aspect_ratio')
    const ratio = buildSubmission('MINIMAX_IMAGES', { ...input, protocolFields: { ratio: '16:9' }, protocolContext: { documentation } })
    expect(payload(ratio.body)).toHaveProperty('aspect_ratio', '16:9')
  })
  it('maps Imagen ratio and tier independently and keeps public aliases intact', () => {
    const documentation=doc('client/imagen-images')
    const request=buildSubmission('IMAGEN_IMAGES',{...input,protocolFields:{ratio:'16:9',resolution:'2K'},protocolContext:{documentation}})
    expect(request.path).toContain('/public-image:predict')
    expect(request.body).toMatchObject({parameters:{aspectRatio:'16:9',sampleImageSize:'2K'}})
  })
  it('resolves Gemini preview aliases and omits optional geometry unless selected', () => {
    const documentation=doc('client/gemini-images')
    expect(parameterModel(documentation,'gemini-3.1-flash-image-preview')?.id).toBe('gemini-3.1-flash-image')
    const request=buildSubmission('GEMINI',{...input,model:'gemini-3.1-flash-image-preview',protocolContext:{documentation}})
    expect(payload(request.body)).not.toHaveProperty('generationConfig.imageConfig')
    const configured=buildSubmission('GEMINI',{...input,model:'gemini-3.1-flash-image-preview',protocolFields:{ratio:'16:9',size:'2K'},protocolContext:{documentation}})
    expect(payload(configured.body)).toMatchObject({generationConfig:{imageConfig:{aspectRatio:'16:9',imageSize:'2K'}}})
  })
  it('does not guess a model or accidentally choose edit/poll by array order',()=>{
    const documentation=doc('client/openai-images')
    expect(parameterModel(documentation,input.model)).toBeUndefined()
    expect(()=>buildSubmission('OPENAI',{...input,protocolContext:{documentation}})).toThrow('参数参考模型')
    const jimeng=doc('client/jimeng-images'); delete jimeng.generate_example
    expect(generationExample(jimeng)?.id).toBe('submit')
    jimeng.examples=jimeng.examples.filter(example=>example.id!=='submit')
    expect(generationExample(jimeng)).toBeUndefined()
  })
  it('rejects invalid transforms, malformed dimensions and documentary reference URLs',()=>{
    const original=doc('client/jimeng-images')
    for(const size of ['0x100','1e3x100','1024x-2','9007199254740992x2']) expect(()=>buildSubmission('JIMENG_IMAGES',{...input,protocolFields:{size},protocolContext:{documentation:original}})).toThrow()
    const changed=structuredClone(original); generationExample(changed)!.bindings![0].transform='script' as never
    expect(readDocumentation(changed)).toBeUndefined()
    const bad=structuredClone(original); bad.generate_example='edit'
    expect(()=>buildSubmission('JIMENG_IMAGES',{...input,protocolContext:{documentation:bad}})).toThrow('占位参考图')
  })
  it('Stability uses the native core operation and a separate public-model header',()=>{
    const request=buildSubmission('STABILITY_IMAGES',{...input,protocolFields:{ratio:'16:9'},protocolContext:{documentation:doc('client/stability-images')}})
    expect(request.path).toBe('/protocols/stability/v1/stable-image/generate/core')
    expect(request.headers['X-Media2API-Model']).toBe('public-image')
    expect(payload(request.body)).toMatchObject({aspect_ratio:'16:9'})
  })
})
