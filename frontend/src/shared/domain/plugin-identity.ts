export function validPluginIdentity(id: string, version: string): boolean {
  if (!/^[a-z0-9][a-z0-9._-]{0,95}$/.test(id) || version.length > 64
    || !/^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$/.test(version)) return false
  const prerelease = version.split('+')[0].split('-').slice(1).join('-')
  return !prerelease.split('.').some(part => /^0[0-9]+$/.test(part))
}

/** Mirrors SDK PluginKey: an installed code revision may use a non-semver exact token. */
export function validExecutorIdentity(id: unknown, version: unknown): id is string {
  const token = (value: unknown): value is string => typeof value === 'string' && value.trim() === value && !!value
    && !/[\r\n]/.test(value) && new TextEncoder().encode(value).length <= 256 && value.toLowerCase() !== 'latest'
  return token(id) && token(version) && !/[\^~*<>=,|]/.test(version)
}
