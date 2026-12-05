import { inject, provide, type InjectionKey } from 'vue';
import type { createWorkspace } from './createWorkspace';

/** The flat workspace API provided once by <App> and injected by panes. */
export type WorkspaceContext = ReturnType<typeof createWorkspace>;

export const workspaceKey: InjectionKey<WorkspaceContext> = Symbol('workspace');

export function provideWorkspace(workspace: WorkspaceContext) {
  provide(workspaceKey, workspace);
}

export function useWorkspace(): WorkspaceContext {
  const workspace = inject(workspaceKey);
  if (!workspace) throw new Error('workspace context is missing');
  return workspace;
}
