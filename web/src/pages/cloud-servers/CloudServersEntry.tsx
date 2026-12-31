// Lazy route entry for /cloud (docs/design/machine-cloud-ops.md "The panel"): nothing of it is on the first screen.
import { createElement, type ReactNode } from "react";
import { lazyPage } from "../../lib/lazy-page";
import type { CloudServersPageProps } from "./CloudServersPage";

const CloudServersRoute = lazyPage(() => import("./CloudServersPage").then((m) => m.CloudServersPage), { page: true });

export function cloudServersRouteNode(props: CloudServersPageProps): ReactNode {
  return createElement(CloudServersRoute, props);
}
