#!/usr/bin/env python3
"""Collect exact publisher-quoted Google scores/counts for existing branches.

Uses the same public HHWT pagination as its food listing client and FoodTrip's
published city cards. No reviewer names or review prose are retained.
"""
import argparse,json,pathlib,re,urllib.parse
from bs4 import BeautifulSoup
from public_sources import Sources,stamp,digest,brand,address_match

def name_matches(name,row):
 a,b=brand(name),brand(row['name'])
 return a==b or a.replace(' ','')==b.replace(' ','') or (len(a)>=6 and (a.startswith(b+' ') or b.startswith(a+' ')))

def observations(body,url,source):
 if source['parser']=='hhwt':
  data=json.loads(body)
  for venue in data.get('venues',[]):
   if venue.get('is_business_closed') or venue.get('is_test_venue'):continue
   try:value=float(venue['rating_google']);count=float(venue['rating_google_total'])
   except (KeyError,TypeError,ValueError):continue
   if not 0<value<=5 or count<=0 or not count.is_integer():continue
   yield venue['name'],venue.get('address',''),(venue.get('latitude'),venue.get('longitude')),value,int(count),url+'#venue-'+str(venue['id']),'Have Halal Will Travel'
 else:
  soup=BeautifulSoup(body,'html.parser')
  for card in soup.select('li[id^="p-"]'):
   name=card.select_one('strong');hit=re.search(r'★\s*([0-5](?:\.\d+)?)\s*·\s*([\d,]+) Google reviews\s*·\s*(.+)$',card.get_text(' ',strip=True))
   if not name or not hit:continue
   yield name.get_text(' ',strip=True),hit[3].rsplit('·',1)[-1].strip(),None,float(hit[1]),int(hit[2].replace(',','')),url+'#'+card['id'],'FoodTrip'

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--live',required=True);ap.add_argument('--workdir',required=True);ap.add_argument('--out',required=True);ap.add_argument('--sources',default='rating-sources.json');ap.add_argument('--offline',action='store_true');args=ap.parse_args()
 outlets=json.loads(pathlib.Path(args.live).read_text())['outlets'];f=Sources(pathlib.Path(args.workdir)/'pages',min_delay=1);rows={};errors=[]
 if args.offline:f.get=lambda url:f.path(url).read_bytes()
 for source in json.loads(pathlib.Path(args.sources).read_text()):
  if source['parser'] not in ('hhwt','foodtrip'):continue
  url=source['url'];page=1;pages=1;targets=[r for r in outlets if r['city']==source['city'] and not r.get('duplicate_of') and not r.get('excluded_reason')]
  while page<=min(pages,75):
   try:
    body=f.get(url)
    if source['parser']=='hhwt':pages=int(json.loads(body).get('page_count',1))
    for name,address,geo,value,count,link,publisher in observations(body,url,source):
     matches=[r for r in targets if name_matches(name,r) and address_match(address,r,geo)]
     if len(matches)!=1:continue
     outlet=matches[0];key='rating-'+digest(link+'|Google|'+outlet['key']);rows[key]=dict(id=key,outlet_keys=[outlet['key']],city=outlet['city'],platform='Google',reported_by=publisher,rating=value,best_rating=5,review_count=count,url=link,checked=stamp())
   except Exception as e:errors.append(dict(url=url,error=str(e)));break
   page+=1;u=urllib.parse.urlsplit(source['url']);query=dict(urllib.parse.parse_qsl(u.query));query['page']=str(page);url=urllib.parse.urlunsplit(u._replace(query=urllib.parse.urlencode(query)))
  print(json.dumps(dict(source=source['name'],observations=len(rows),errors=len(errors))),flush=True)
 path=pathlib.Path(args.out);path.write_text(json.dumps(dict(outlets=[],menus=[],ratings=list(rows.values())),ensure_ascii=False,indent=2));path.with_suffix('.report.json').write_text(json.dumps(dict(observations=len(rows),errors=errors),indent=2))
if __name__=='__main__':main()
