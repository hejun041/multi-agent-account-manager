#!/usr/bin/env python3
"""Fetch a published Intel build and check it without launching or installing it."""
import hashlib,json,re,subprocess,sys,tempfile,tarfile,plistlib,os,shutil
from pathlib import Path
repo=Path(__file__).resolve().parent.parent
base='https://github.com/hejun041/multi-agent-account-manager/releases'
def run(*a):
 return subprocess.check_output(a,text=True).strip()
commit=run('git','-C',repo,'rev-parse','--verify','--end-of-options',sys.argv[1]+'^{commit}' if len(sys.argv)>1 else 'HEAD')
def check(test,message):
 if not test:raise RuntimeError(message)
def fetch(name):
 url=base+'/latest/download/'+name
 subprocess.run(['curl','--proto','=https','--proto-redir','=https','--connect-timeout','12','--max-time','300','--retry','3','-fsSL',url,'-o',name],check=True)
def sha(name):
 return hashlib.sha256(Path(name).read_bytes()).hexdigest()
out=Path.home()/'Downloads'
out.mkdir(exist_ok=True)
with tempfile.TemporaryDirectory(dir=out) as tmp:
 os.chdir(tmp)
 fetch('latest.json')
 m=json.loads(Path('latest.json').read_bytes())
 check(m['notes'].endswith(commit),'Release does not match commit '+commit)
 a=m['platforms']['macos']
 name='diehao-community-intel.app.tar.gz'
 check(a['filename']==name and a['url'].startswith(base+'/download/'),'Unexpected asset')
 check(re.fullmatch(r'\d+\.\d+\.\d+\+fork\.\d+',m['version']),'Unexpected version')
 fetch('SHA256SUMS')
 files=['latest.json',name,'retry-intel.tar.gz']
 sums={line.split()[1]:line.split()[0] for line in Path('SHA256SUMS').read_text().splitlines()}
 for f in files:
  if f!='latest.json': fetch(f)
  check(sha(f)==sums[f],f+' digest mismatch')
 check(sha(name)==a['sha256'] and Path(name).stat().st_size==a['size'],'manifest mismatch')
 for f in files[1:]:
  with tarfile.open(f) as archive:
   for entry in archive:
    p=Path(entry.name)
    check(not p.is_absolute() and '..' not in p.parts and (entry.isfile() or entry.isdir()),'Unexpected archive entry')
  subprocess.run(['tar','-xzf',f],check=True)
 app=Path('叠号.app')
 exe=app/'Contents/MacOS/multi-agent-account-manager'
 info=plistlib.loads((app/'Contents/Info.plist').read_bytes())
 check(info['CFBundleIdentifier']=='com.ldjx.accountmanager' and info['CFBundleShortVersionString']==m['version'].split('+')[0],'unexpected bundle metadata')
 subprocess.run(['codesign','--verify','--deep','--strict','--verbose=2','-R=identifier "com.ldjx.accountmanager" and certificate leaf = H"957B2ABE2E7AA19369399A0E76A3FCC6EFF87ED6"',app],check=True)
 for x in [exe,app/'Contents/MacOS/sing-box','diehao-retry']:
  subprocess.run(['lipo',x,'-verify_arch','x86_64'],check=True)
 dst=out/('叠号社区版-'+m['version']+'-Intel-'+commit[:7])
 check(not dst.is_symlink(),'Unexpected destination link')
 dst.mkdir(mode=0o700,exist_ok=True)
 for f in files+['SHA256SUMS']:
  check(not (dst/f).is_symlink(),'Unexpected file link')
  check(not (dst/f).exists() or sha(dst/f)==sha(f),'Refusing to replace existing download')
  if not (dst/f).exists(): shutil.move(f,dst/f)
 print('PASS',dst,commit,sha(dst/name))
