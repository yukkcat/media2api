import { describe, expect, it } from 'vitest'
import { nativePoll, readNativeTask } from '../src/features/playground/protocol-tasks'

const origin = 'http://127.0.0.1:5173'
const jobID = 'job_01ARZ3NDEKTSV4RRFFQ69G5FAV'
describe('native protocol queries stay on Media2API', () => {
  it('queries FLUX once admitted instead of submitting another generation', () => {
    expect(nativePoll('FLUX_IMAGES', 'public-image', jobID, { polling_url: `https://api.bfl.ai/v1/get_result?id=${jobID}` }, origin)).toEqual({ path: `/protocols/flux/v1/get_result?id=${jobID}` })
    expect(nativePoll('FLUX_IMAGES', 'public-image', jobID, { polling_url: `//api.bfl.ai/v1/get_result?id=${jobID}` }, origin)).toEqual({ path: `/protocols/flux/v1/get_result?id=${jobID}` })
  })
  it('keeps same-origin result links', () => {
    expect(nativePoll('FIREFLY_IMAGES', 'public-image', jobID, { links: { result: { href: `${origin}/protocols/firefly/v3/status/${jobID}` } } }, origin)?.path).toBe(`/protocols/firefly/v3/status/${jobID}`)
  })
  it('queries Hunyuan with its action header and original model', () => {
    expect(nativePoll('HUNYUAN_IMAGES', 'public-image', jobID, {}, origin)).toEqual({ path: '/protocols/hunyuan/v1/models/public-image', body: { JobId: jobID }, headers: { 'X-TC-Version': '2023-09-01', 'X-TC-Action': 'QueryHunyuanImageJob' } })
    expect(readNativeTask('HUNYUAN_IMAGES', { Response: { JobId: jobID, JobStatusCode: '2' } })).toMatchObject({ status: 'pending', jobID })
    expect(readNativeTask('HUNYUAN_IMAGES', { Response: { JobStatusCode: '5' } }).status).toBe('succeeded')
    expect(readNativeTask('HUNYUAN_IMAGES', { Response: { JobStatusCode: '4', JobErrorMsg: 'invalid prompt' } })).toMatchObject({ status: 'failed', error: 'invalid prompt' })
  })
  it('queries Jimeng using the task id and preserves delivery selection', () => {
    expect(nativePoll('JIMENG_IMAGES', 'public-image', jobID, {}, origin, true)).toEqual({ path: '/protocols/jimeng/v1/?Action=CVSync2AsyncGetResult&Version=2022-08-31', body: { req_key: 'public-image', task_id: jobID, req_json: '{"return_url":false}' } })
    expect(readNativeTask('JIMENG_IMAGES', { code: 10000, data: { task_id: jobID } }).jobID).toBe(jobID)
    expect(readNativeTask('JIMENG_IMAGES', { code: 10000, data: { status: 'done' } }).status).toBe('succeeded')
    expect(readNativeTask('JIMENG_IMAGES', { code: 50000, message: 'Image task failed', data: { status: 'done' } })).toMatchObject({ status: 'failed', error: 'Image task failed' })
    expect(readNativeTask('JIMENG_IMAGES', { code: 10000, message: 'Success', data: { status: 'not_found' } })).toMatchObject({ status: 'failed', error: '任务失败或已不可查询。' })
  })
  it('recognizes DashScope task status and MiniMax application failures', () => {
    expect(readNativeTask('WAN_IMAGES', { output: { task_id: jobID, task_status: 'RUNNING' } })).toMatchObject({ jobID, status: 'running' })
    expect(readNativeTask('MINIMAX_IMAGES', { base_resp: { status_code: 1004, status_msg: 'authentication failed' } })).toMatchObject({ status: 'failed', error: 'authentication failed' })
  })
})
