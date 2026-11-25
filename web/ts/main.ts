import { Confirm } from "./controllers/confirm";
import { Drawer } from "./controllers/drawer";
import { Dropdown } from "./controllers/dropdown";
import { Library } from "./controllers/library";
import { Player } from "./controllers/player";
import { PlaylistPicker } from "./controllers/playlist-picker";
import { RowLink } from "./controllers/row-link";
import { ThemeMenu } from "./controllers/theme-menu";
import { register, start } from "./core/registry";
import { initTheme } from "./core/theme";

initTheme();

register("dropdown", Dropdown);
register("theme-menu", ThemeMenu);
register("drawer", Drawer);
register("confirm", Confirm);
register("row-link", RowLink);
register("library", Library);
register("playlist-picker", PlaylistPicker);
register("player", Player);

if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
else start();
