import { AutoSubmit } from "./controllers/auto-submit";
import { Confirm } from "./controllers/confirm";
import { Drawer } from "./controllers/drawer";
import { Dropdown } from "./controllers/dropdown";
import { HoverPreview } from "./controllers/hover-preview";
import { JobLog } from "./controllers/job-log";
import { JobsPage } from "./controllers/jobs-page";
import { JobsPill } from "./controllers/jobs-pill";
import { Library } from "./controllers/library";
import { LiveRegion } from "./controllers/live-region";
import { Player } from "./controllers/player";
import { PlaylistPicker } from "./controllers/playlist-picker";
import { RowLink } from "./controllers/row-link";
import { TaskList } from "./controllers/task-list";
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
register("hover-preview", HoverPreview);
register("playlist-picker", PlaylistPicker);
register("player", Player);
register("auto-submit", AutoSubmit);
register("jobs-pill", JobsPill);
register("jobs-page", JobsPage);
register("job-log", JobLog);
register("live-region", LiveRegion);
register("task-list", TaskList);

if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
else start();
