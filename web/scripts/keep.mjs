// vite empties the output directory; restore the placeholder that lets the
// Go embed directive compile in checkouts without a frontend build.
import { writeFileSync } from "node:fs";
writeFileSync(new URL("../../internal/webui/dist/.keep", import.meta.url), "");
