// Compatibility export for feature-local callers and existing tests.
// Shared statistics parsing belongs to the domain layer so Overview and
// Channels consume the same validated contract without feature coupling.
export * from '@/shared/domain/channel-statistics'