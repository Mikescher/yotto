import { Drawer } from "./controllers/drawer";
import { Dropdown } from "./controllers/dropdown";
import { ThemeMenu } from "./controllers/theme-menu";
import { register, start } from "./core/registry";
import { initTheme } from "./core/theme";

initTheme();

register("dropdown", Dropdown);
register("theme-menu", ThemeMenu);
register("drawer", Drawer);

if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
else start();
