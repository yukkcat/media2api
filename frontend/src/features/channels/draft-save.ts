import type { components } from '@/shared/api/generated'
import type { Channel } from '@/shared/domain/channels'

export type ChannelSettingsTab = 'connection' | 'models' | 'media' | 'rules' | 'responses'
type Version = Channel['config_version']
type Policy = components['schemas']['ChannelPolicy']

/** Only our own confirmed writes may advance another tab's optimistic version. */
export class ChannelSaveVersions {
  private config = new Map<string, Version>()
  private policies = new Map<string, Policy>()

  channel(version: Version): Version {
    let current = version
    while (this.config.has(String(current))) current = this.config.get(String(current))!
    return current
  }

  recordChannel(before: Version, after: Version) {
    if (BigInt(after) > BigInt(before)) this.config.set(String(before), after)
  }

  policy(value: Policy): Policy {
    let current = value
    while (this.policies.has(String(current.version))) current = this.policies.get(String(current.version))!
    return current
  }

  recordPolicy(before: Policy, after: Policy) {
    if (BigInt(after.version) > BigInt(before.version)) this.policies.set(String(before.version), after)
  }
}

/** Preparation validates without writing; execution returns only confirmed success. */
export type PreparedChannelSave = (versions: ChannelSaveVersions) => Promise<boolean>
