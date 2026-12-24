#!/usr/bin/env python3
"""Create the Firestore indexes used by bounded public catalogue queries."""
import argparse,itertools,json,subprocess,time

def definitions():
 for scope,directory,menus in itertools.product((False,True),repeat=3):
  filters=['kind']+(['scope'] if scope else [])+(['directory'] if directory else [])+(['has_menu'] if menus else [])
  for field,direction in [('name_sort','ASCENDING'),('opening_sort','DESCENDING'),('discovery_sort','DESCENDING')]:
   yield [{'fieldPath':f,'order':'ASCENDING'} for f in filters]+[{'fieldPath':field,'order':direction}]
 for scope in (False,True):
  yield [{'fieldPath':f,'order':'ASCENDING'} for f in ['kind']+(['scope'] if scope else [])]+[{'fieldPath':'search_grams','arrayConfig':'CONTAINS'},{'fieldPath':'name_sort','order':'ASCENDING'}]

def canonical(fields):
 return json.dumps([{k:v for k,v in f.items() if k in ('fieldPath','order','arrayConfig')} for f in fields if f['fieldPath']!='__name__'],sort_keys=True)

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--project',required=True);ap.add_argument('--database',required=True);ap.add_argument('--wait',action='store_true');args=ap.parse_args()
 common=['--project='+args.project,'--database='+args.database,'--quiet']
 existing=json.loads(subprocess.check_output(['gcloud','firestore','indexes','composite','list',*common,'--format=json'],text=True))
 known={canonical(i['fields']) for i in existing if (i.get('collectionGroup')=='food_browse_cards' or '/collectionGroups/food_browse_cards/' in i.get('name','')) and i.get('queryScope')=='COLLECTION'}
 for fields in definitions():
  if canonical(fields) in known:continue
  command=['gcloud','firestore','indexes','composite','create',*common,'--collection-group=food_browse_cards','--query-scope=collection','--async','--format=value(name)']
  for field in fields:
   option='array-config=contains' if 'arrayConfig' in field else 'order='+field['order'].lower()
   command.append('--field-config=field-path='+field['fieldPath']+','+option)
  subprocess.run(command,check=True)
 for field in ['json','search_text','search_grams','generation']:
  subprocess.run(['gcloud','firestore','indexes','fields','update',field,*common,'--collection-group=food_browse_cards','--disable-indexes','--async','--format=value(name)'],check=True)
 if args.wait:
  expected={canonical(fields) for fields in definitions()};deadline=time.monotonic()+600
  while True:
   indexes=json.loads(subprocess.check_output(['gcloud','firestore','indexes','composite','list',*common,'--format=json'],text=True))
   ready={canonical(i['fields']) for i in indexes if '/collectionGroups/food_browse_cards/' in i.get('name','') and i.get('state')=='READY'}
   if expected<=ready:break
   if time.monotonic()>=deadline:raise TimeoutError('Catalogue indexes are still building; deployment was not started')
   print('Catalogue indexes ready:',len(expected&ready),'of',len(expected),flush=True);time.sleep(10)
  print('All catalogue query indexes are READY.')
 else:print('Catalogue query indexes configured; wait for READY before deployment.')

if __name__=='__main__':main()
