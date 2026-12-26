import { join } from "node:path";
import { root } from "./lib.mjs";
import { serve } from "./serve.mjs";

/** The page that was built last, unless another folder is named. */
export const replay = (port = 8099, { site = join(root, "web", "out"), base = "" } = {}) => serve(port, { site, base });
