import assert from "node:assert/strict";
import { build } from "esbuild";
import { runInNewContext } from "node:vm";

const { outputFiles } = await build({
  entryPoints: ["src/desktopTrace.ts"], bundle: true, write: false, format: "iife", globalName: "trace"
});
const { recordToolActivity: update, renderToolActivity: render } = runInNewContext(
  outputFiles[0].text + ";trace",
  { document: { addEventListener() {}, documentElement: {} }, navigator: { language: "zh" } }
);
const entry = { step: 1, index: 0, source: "model", purpose: "查看目录", label: "命令", command: "<script>test" };
for (const phase of ["waiting","running","done"]) update("m", {...entry, phase});
update("m", {...entry,index:1,phase:"failed",source:"summary",purpose:"定位配置"});
update("m", {...entry,step:2,phase:"waiting"});
const live = render("m","waiting_approval");
assert.equal((live.match(/class="dt-row"/g) ?? []).length,3);
for (const marker of ["待确认","失败","公开摘要","本步目的","执行记录 · 2 项","&lt;script&gt;"]) assert(live.includes(marker));
assert(!live.includes("<script>"));
assert.equal(render("another","done"),"");
update("m",{...entry,step:2,phase:"denied"});
assert(render("m","done").includes("执行记录 · 3 项"));
assert(render("m","done").includes("已拒绝"));
for (let n=3;n<510;n++) update("m",{...entry,step:n,phase:"done"});
assert(render("m","done").includes("执行记录 · 500 项"));
console.log("PASS activity transitions, tool grouping, isolation, escaping, retention");
