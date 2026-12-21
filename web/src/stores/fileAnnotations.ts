import type { ProjectedState } from '@/kernel/projector'

// Legacy IDs contain only the path. Reuse them only for the workspace
// that registered the artifact, and namespace new IDs across workspaces.
export function fileArtifactId(projected: Pick<ProjectedState, 'artifacts'>, workspaceId: string, path: string) {
  const legacy = `file:${path}`
  if (!workspaceId || projected.artifacts.some(a => a.id === legacy && a.workspaceId === workspaceId)) {
    return legacy
  }
  return `file@${encodeURIComponent(workspaceId)}:${path}`
}
