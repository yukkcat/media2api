/** Every remote profile uses the same S3-compatible storage driver. */
export type StorageProvider = 'S3'
export type StoragePreset = 'R2' | 'COS' | 'OSS' | 'MINIO' | 'CUSTOM'

export type StorageProfile = {
  id: string
  name: string
  provider: StorageProvider
  endpoint: string
  public_endpoint: string
  bucket: string
  region: string
  secure: boolean
  path_style: boolean
  access_key_configured: boolean
  secret_key_configured: boolean
  in_use: boolean
}

export type StorageProfileSecrets = {
  access_key: string
  secret_key: string
}
