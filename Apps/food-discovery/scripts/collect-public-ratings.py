#!/usr/bin/env python3
"""Collect publisher-quoted Google ratings, matched by name AND branch address.
Only already-listed outlets are enriched. User review excerpts are not collected.
"""
import argparse,json,pathlib,re
from bs4 import BeautifulSoup
from public_sources import Sources,stamp,digest,name_match,address_match,jsonld,brand
ROOT='https://www.top-rated.online'
CITIES={'Singapore':('Singapore',['Singapore','Tampines','Woodlands','Bedok','Yishun','Jurong%2BEast']),'Johor Bahru':('Malaysia',['Johor%2BBahru','Skudai','Masai','Iskandar%2BPuteri']),'Kuala Lumpur':('Malaysia',['Kuala%2BLumpur']),'Penang':('Malaysia',['George%2BTown','Bayan%2BLepas','Butterworth','Bukit%2BMertajam'])}

def match_name(name,r):
 if name_match(name,r):return True
 trim=lambda n:re.sub(r'^(?:restoran|restaurant|cafe)\s+','',brand(n))
 a,b=trim(name),trim(r['name'])
 return len(a)>=6 and (a==b or a.startswith(b+' ') or b.startswith(a+' ') or a.replace(' ','')==b.replace(' ',''))

def detail(body,link,targets):
 s=BeautifulSoup(body,'html.parser');rows=[]
 for node in jsonld(s):
  if node.get('@type') not in ('Restaurant','LocalBusiness','CafeOrCoffeeShop','FoodEstablishment'):continue
  name=node.get('name','');a=node.get('address') or {};a=(a.get('streetAddress','')+' '+a.get('addressLocality','')) if isinstance(a,dict) else str(a);g=node.get('geo') or {};geo=(g.get('latitude'),g.get('longitude')) if g else None
  matched=[r for r in targets if match_name(name,r) and address_match(a,r,geo)]
  if len(matched)!=1:continue
  rating=node.get('aggregateRating') or {}
  try:value=float(rating['ratingValue']);best=float(rating.get('bestRating',5));count=int(rating['reviewCount'])
  except (KeyError,TypeError,ValueError):continue
  if not 0<=value<=best or best!=5 or count<0:continue
  r=matched[0];rows.append({'id':'rating-'+digest(link+'|'+r['key']),'outlet_keys':[r['key']],'city':r['city'],'platform':'Google','reported_by':'Top-Rated.online','rating':value,'best_rating':best,'review_count':count,'url':link,'checked':stamp()})
 if not rows:
  heading=s.select_one('h1');name=heading.get_text(' ',strip=True) if heading else '';address=s.select_one('address');address=address.get_text(' ',strip=True) if address else ''
  matched=[r for r in targets if match_name(name,r) and address_match(address,r)]
  if len(matched)==1:
   for node in s.find_all(string=re.compile(r'^\s*\([\d.,]+[KkMm+]? reviews\)\s*$')):
    parent=node.parent.parent;text=parent.get_text(' ',strip=True);hit=re.fullmatch(r'([0-5](?:\.\d+)?)\s*\(([\d.,]+[KkMm+]?) reviews\)',text)
    if not hit:continue
    r=matched[0];label=hit[2];row={'id':'rating-'+digest(link+'|'+r['key']),'outlet_keys':[r['key']],'city':r['city'],'platform':'Google','reported_by':'Top-Rated.online','rating':float(hit[1]),'best_rating':5,'url':link,'checked':stamp()}
    if re.fullmatch(r'[\d,]+',label):row['review_count']=int(label.replace(',',''))
    else:row['review_count_label']=label;row['review_count_precision']='rounded' if '+' not in label else 'lower_bound'
    rows.append(row);break
 return rows

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--live',required=True);ap.add_argument('--workdir',required=True);ap.add_argument('--out',required=True);ap.add_argument('--offline',action='store_true');args=ap.parse_args()
 live=json.loads(pathlib.Path(args.live).read_text());outlets=live['outlets'];root=pathlib.Path(args.workdir);f=Sources(root/'pages',min_delay=10);rows={};seen=set();failures=0
 if args.offline:f.get=lambda url:f.path(url).read_bytes()
 for city,(country,slugs) in CITIES.items():
  targets=[r for r in outlets if r['city']==city]
  for slug in slugs:
   for category in ['%40halal_restaurant','%40restaurant']:
    url=ROOT+'/countries/'+country+'/cities/'+slug+'/'+category
    try:soup=BeautifulSoup(f.get(url),'html.parser')
    except Exception:failures+=1;continue
    links={a['href']:a.get_text(' ',strip=True) for a in soup.select('a[href]') if '/place/p/' in a['href'] and a.get_text(' ',strip=True)}
    for link,name in links.items():
     if link in seen:continue
     seen.add(link);candidates=[r for r in targets if match_name(name,r)]
     if not candidates:continue
     try:
      for row in detail(f.get(link),link,candidates):rows[row['id']]=row
     except Exception:failures+=1
    temp=pathlib.Path(args.out+'.tmp');temp.write_text(json.dumps({'outlets':[],'menus':[],'ratings':list(rows.values())},ensure_ascii=False,indent=2));temp.replace(args.out)
    print(json.dumps({'city':city,'index':slug,'rating_observations':len(rows),'unavailable':failures}),flush=True)
 print('Collected source-attributed review counts:',len(rows),flush=True)
if __name__=='__main__':main()
