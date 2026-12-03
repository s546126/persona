// Panel-tier React context bridging Core TaskDetailView's sticky top bar breadcrumb with optional
// `tasks.detail` slot contributors (zero module imports, keeps Core unaware of modules, #19908 P4-14b).
import { createContext, useContext } from "react";

export interface TaskDetailBreadcrumbData {
  direction?: {
    id: string;
    label: string;
    onOpen?: () => void;
  };
  parent?: {
    id: string;
    title: string;
    onOpen: () => void;
  };
  childProgress?: {
    done: number;
    total: number;
    needsYou?: number;
  };
}

export interface TaskDetailHeaderBridge {
  setBreadcrumb: (data: TaskDetailBreadcrumbData | null) => void;
}

export const TaskDetailHeaderContext = createContext<TaskDetailHeaderBridge | null>(null);

export function useTaskDetailHeaderBridge(): TaskDetailHeaderBridge | null {
  return useContext(TaskDetailHeaderContext);
}
