// Context linking TaskWorkspaceBoard's right-pane dual-mode canvas with TaskWorkspaceDetailContext
// rendered inside Core TaskDetailView (#19908 P4-14b). Clicking a direction breadcrumb in a task
// detail switches back to Direction Workspace Mode scoped to that direction.
import { createContext, useContext } from "react";

export interface WorkspaceScopeContextValue {
  activeDirectionId: string;
  openWorkspaceScope: (directionId: string) => void;
}

export const WorkspaceScopeContext = createContext<WorkspaceScopeContextValue | null>(null);

export function useWorkspaceScope(): WorkspaceScopeContextValue | null {
  return useContext(WorkspaceScopeContext);
}
