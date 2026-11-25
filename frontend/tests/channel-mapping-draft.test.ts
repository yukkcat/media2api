import { describe, expect, it } from 'vitest'
import { mappingChanges, mappingJSON, parseMappingJSON, savedMappings, validateMappings } from '../src/features/channels/mapping-draft'
import type { ChannelModel } from '../src/features/channels/model-data'

const row = (name: string, upstream = 'gpt-6', status = 'ACTIVE') => ({ model: { id: name, public_id: name }, revision: { id: `rev-${name}` }, route: { upstream_model_id: upstream, status } }) as ChannelModel
describe('channel mapping drafts', () => {
  it('roundtrips many public names pointing at one upstream model', () => {
    const rows = parseMappingJSON('{"gpt-6-1":"gpt-6","gpt-6-2":"gpt-6"}')
    expect(validateMappings(rows)).toEqual([{ public_id: 'gpt-6-1', upstream_model_id: 'gpt-6' }, { public_id: 'gpt-6-2', upstream_model_id: 'gpt-6' }])
    expect(JSON.parse(mappingJSON(rows))).toEqual({ 'gpt-6-1': 'gpt-6', 'gpt-6-2': 'gpt-6' })
  })
  it.each(['{"a":"x","a":"y"}', '{"a":"x"," a ":"y"}', '{"a":"x","\\u0061":"y"}'])('rejects duplicate names before JSON.parse can discard them: %s', json => {
    expect(() => parseMappingJSON(json)).toThrow('重复')
  })
  it.each(['[]', 'null', '{"a":2}', '{"a":{"nested":"x"}}', '{"":"x"}', '{"a":""}', '{"a":"x",}'])('rejects invalid mappings: %s', json => {
    expect(() => parseMappingJSON(json)).toThrow()
  })
  it('supports escaped punctuation and special object keys safely', () => {
    const input = String.raw`{"a\"b":"x,{:}\"","__proto__":"vendor"}`
    expect(JSON.parse(mappingJSON(parseMappingJSON(input)))).toEqual(JSON.parse(input))
  })
  it('renaming removes the previous alias and never adds the upstream name', () => {
    const existing = [row('gpt-6-1')]
    expect(mappingChanges(parseMappingJSON('{"gpt-6-2":"gpt-6"}'), existing)).toEqual({ mappings: [{ public_id: 'gpt-6-2', upstream_model_id: 'gpt-6' }], remove_revision_ids: ['rev-gpt-6-1'] })
  })
  it('preserves disabled associations and only submits actual changes', () => {
    const existing = [row('a', 'gpt-6', 'DISABLED'), row('b')]
    expect(mappingChanges(savedMappings(existing), existing)).toEqual({ mappings: [], remove_revision_ids: [] })
    expect(mappingChanges(parseMappingJSON('{}'), existing).remove_revision_ids).toEqual(['rev-a', 'rev-b'])
    expect(mappingChanges(parseMappingJSON('{"a":"new","b":"gpt-6"}'), existing).mappings).toEqual([{ public_id: 'a', upstream_model_id: 'new', expected_revision_id: 'rev-a' }])
  })
})
