import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { transformSync } from 'esbuild';
import vm from 'node:vm';
const src = readFileSync('src/main.ts','utf8');
const rust = readFileSync('src-tauri/src/updater.rs','utf8');
const repo = 'hejun041/multi-agent-account-manager';
const urls = rust.split('const RAW_SERVER_URL')[0].match(/https:[^"]+/g);
assert.equal(urls.length,5);
assert(urls.every(url => url.includes('/'+repo+'/releases')));
assert(urls.some(url => url.endsWith('/latest-community.json')));
assert(rust.includes('-R=identifier "com.ldjx.accountmanager" and certificate leaf = H"957B2ABE2E7AA19369399A0E76A3FCC6EFF87ED6"'), 'Mac update signing identity missing');
const names = ['renderSponsorsTopbarChip','renderWelfareTopbarChip','renderMobileWelfareEntry',
  'getActiveWelfareSponsors','getActiveProxyPoolSponsors','getActiveAccountProxySponsors',
  'getActiveBannerSponsors','getActiveSidebarSponsors'];
const code = names.map(name => {
  const i=src.indexOf('function '+name+'(');
  assert(i>=0,name);
  return src.slice(i,src.indexOf('\n}',i)+2);
}).join('\n');
const flag=src.match(/^const SHOW_PROMOTIONS = .*;$/m)?.[0];
assert(flag,'fork promotion flag missing');
const ctx=vm.createContext({snapshot:{cloudAccount:{loggedIn:true}},welfareState:{sponsors:{enabled:true,items:[{enabled:true}]}}});
vm.runInContext(transformSync(flag+'\n'+code,{loader:'ts'}).code,ctx);
for(const name of names) assert.equal(ctx[name]().length,0,name);
assert(!src.includes('class="account-panel-section account-wins-bar"'));
assert(!src.includes('for="appearance-sponsor-banner-enabled"'));
assert(src.includes('invoke<AnnouncementsPayload>("get_announcements"'));
for(const api of ['get_sponsors','get_current_lottery','get_my_wins']) {
  const pos=src.indexOf('("'+api+'"');
  assert(pos>0 && src.slice(pos-100,pos).includes('SHOW_PROMOTIONS'),api);
}
console.log('PASS fork updater URLs, signed-in mobile, desktop, banners and proxy panels');
