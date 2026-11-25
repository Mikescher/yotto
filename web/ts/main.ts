import { Drawer } from "./controllers/drawer";
import { Dropdown } from "./controllers/dropdown";
import { ThemeMenu } from "./controllers/theme-menu";
import { getHTML, getJSON, request, sendJSON } from "./core/http";
import { register, start } from "./core/registry";
import { swap } from "./core/swap";
import { initTheme } from "./core/theme";
import { toast } from "./core/toast";

initTheme();

register("dropdown", Dropdown);
register("theme-menu", ThemeMenu);
register("drawer", Drawer);

// console handle for debugging; controllers import the modules directly
(window as unknown as { yotto: unknown }).yotto = { toast, swap, request, getJSON, sendJSON, getHTML };

if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
else start();
