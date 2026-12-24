#!/usr/bin/env python3
"""Import a validated catalogue snapshot using a short-lived active gcloud token.

No credentials are written to disk or passed as command-line arguments. The Go
importer performs validation and holds the same ingestion lease as production.
"""
import argparse,json,os,pathlib,shlex,subprocess

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--file',type=pathlib.Path);ap.add_argument('--command',choices=['import-catalogue','refresh-ratings','refresh-regional','refresh-menus','publish-catalogue','export-collection-input','export-overture-review'],default='import-catalogue');ap.add_argument('--month');ap.add_argument('--binary',type=pathlib.Path,required=True);ap.add_argument('--out',type=pathlib.Path,default=pathlib.Path('/tmp/food-catalogue-import-output'));args=ap.parse_args()
 env=os.environ.copy();dotenv=pathlib.Path('.env')
 if dotenv.exists():
  for line in dotenv.read_text().splitlines():
   line=line.strip().removeprefix('export ')
   if line.startswith('#') or '=' not in line:continue
   key,value=line.split('=',1)
   if key in ('GOOGLE_CLOUD_PROJECT','FIRESTORE_DATABASE'):
    parsed=shlex.split(value,comments=True)
    if len(parsed)!=1:raise ValueError('Invalid local cloud configuration')
    env[key]=parsed[0]
 if not env.get('GOOGLE_CLOUD_PROJECT'):raise ValueError('Configure the cloud project outside Git')
 env['FOOD_ADMIN_ACCESS_TOKEN']=subprocess.check_output(['gcloud','auth','print-access-token'],text=True).strip()
 command=[str(args.binary.resolve()),args.command,'--out='+str(args.out.resolve())]
 if args.month:
  if args.command!='export-overture-review':raise ValueError('--month applies only to export-overture-review')
  command.append('--overture-month='+args.month)
 if args.command=='import-catalogue':
  if not args.file:raise ValueError('--file is required for imports')
  command.append('--file='+str(args.file.resolve()))
 subprocess.run(command,env=env,check=True)
 if args.file:
  data=json.loads(args.file.read_text());print('Imported:',{k:len(data.get(k) or []) for k in ('outlets','menus','ratings')})
 else:print('Completed:',args.command)
if __name__=='__main__':main()
