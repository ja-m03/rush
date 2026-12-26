import { type RefObject, useCallback, useEffect, useState } from "react";

/** True for somebody who asked their device to save data. */
export const saving = () => !!(navigator as { connection?: { saveData?: boolean } }).connection?.saveData || matchMedia("(prefers-reduced-data: reduce)").matches;

/** True once a part of the page is about to be seen. Its recording is loaded then and not before,
 *  and only when it really is seen for somebody who saves data.
 *  A link to it does not wait for that: a page in a background tab sees nothing at all. */
export function useNear(of: RefObject<HTMLElement | null>): [near: boolean, come: () => void] {
  const [near, setNear] = useState(false);
  useEffect(() => {
    if (near || !of.current) return;
    const eye = new IntersectionObserver((all) => { if (all.some((e) => e.isIntersecting)) setNear(true); }, { rootMargin: saving() ? "0px" : "100% 0px" });
    eye.observe(of.current);
    return () => eye.disconnect();
  }, [near, of]);
  return [near, useCallback(() => setNear(true), [])];
}
