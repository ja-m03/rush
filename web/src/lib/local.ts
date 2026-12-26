import { useSyncExternalStore } from "react";

declare global { interface Window { __RUSH_LOCAL__?: boolean } }
const never = () => () => {};
/** True when the local service delivers this page, so it can run things live. */
export const useLocal = () => useSyncExternalStore(never, () => window.__RUSH_LOCAL__ === true, () => false);
