#!/usr/bin/env python3
"""Discover public restaurant menus and ratings, matching both name and branch.

Restaurant Guru review keywords never count as menu items. Only actual menu
images are proposed for OCR; rating platforms remain separate observations.
"""
import argparse,concurrent.futures,json,pathlib,re,threading,time
from bs4 import BeautifulSoup
from public_sources import Sources,stamp,digest,brand,aliases,name_match,address_match,jsonld
ROOT='https://restaurantguru.com'
CITY_ROOTS={'Singapore':['Singapore'],'Kuala Lumpur':['Kuala-Lumpur'],'Johor Bahru':['Johor-Bahru','Skudai','Nusajaya','Masai'],'Penang':['George-Town','Bayan-Lepas','Bukit-Mertajam','Butterworth','Gelugor','Tanjung-Tokong']}

def parse_index(body):
 s=BeautifulSoup(body,'html.parser');rows=[]
 for a in s.select('a.card__link[href]'):
  link=a.get('href','');name=a.get('title') or a.get_text(' ',strip=True)
  if link.startswith(ROOT+'/') and link.count('/')==3 and name:rows.append({'name':name.strip(),'url':link})
 # Older index layouts use the same public name anchor inside restaurant cards.
 if not rows:
  for a in s.select('a.restaurant_name[href]'):rows.append({'name':a.get_text(' ',strip=True),'url':a['href']})
 return rows

def parse_detail(body,link):
 s=BeautifulSoup(body,'html.parser');name=s.select_one('h1');name=name.get_text(' ',strip=True) if name else ''
 address='';geo=None;ratings=[]
 for node in jsonld(s):
  if node.get('@type') not in ('Restaurant','CafeOrCoffeeShop','LocalBusiness'):continue
  a=node.get('address') or {};address=a.get('streetAddress','')+' '+a.get('addressLocality','') if isinstance(a,dict) else str(a)
  g=node.get('geo') or {}
  if 'latitude' in g:geo=(g['latitude'],g.get('longitude'))
 for selector in ['[itemprop="streetAddress"]','.restaurant_address','.address','.address_info']:
  node=s.select_one(selector)
  if node:address+=' '+node.get('content',node.get_text(' ',strip=True))
 # Public microdata and map attributes, never hidden/admin APIs.
 lat=s.select_one('[itemprop="latitude"]');lon=s.select_one('[itemprop="longitude"]')
 if lat and lon:geo=(lat.get('content',lat.get_text()),lon.get('content',lon.get_text()))
 if not geo:
  node=s.select_one('[data-lat][data-lng]')
  if node:geo=(node['data-lat'],node['data-lng'])
 # Rating rows identify the platform explicitly. Visitor-review excerpts are ignored.
 for node in s.select('.rating_row,.rating_block,.rating_system,.rating_systems .item,.rating_systems > div'):
  text=node.get_text(' ',strip=True)
  for m in re.finditer(r'\b(Google|Foursquare|Facebook|Tripadvisor|Trip)\s*\(?\s*(\d(?:\.\d+)?)\s*/\s*(5|10)\s*\)?\s*([\d,]+)',text,re.I):
   platform=m[1].title();ratings.append({'platform':platform,'rating':float(m[2]),'best_rating':int(m[3]),'review_count':int(m[4].replace(',',''))})
 if not ratings:
  # Limit text parsing to the ratings section; never interpret review text as totals.
  text=s.get_text(' ',strip=True);m=re.search(r'Ratings of .*?(?=Visitors.? reviews|$)',text,re.I)
  if m:
   for hit in re.finditer(r'\b(Google|Foursquare|Facebook|Tripadvisor|Trip)\s*\(?\s*(\d(?:\.\d+)?)\s*/\s*(5|10)\s*\)?\s*([\d,]+)',m[0],re.I):ratings.append({'platform':hit[1].title(),'rating':float(hit[2]),'best_rating':int(hit[3]),'review_count':int(hit[4].replace(',',''))})
 return {'name':name,'address':address.strip(),'geo':geo,'ratings':ratings,'url':link}

def menu_images(body,link):
 s=BeautifulSoup(body,'html.parser');images=[];seen=set()
 for img in s.select('img'):
  url=img.get('data-src') or img.get('src','');alt=img.get('alt','')
  if 'menu' not in alt.lower() or not re.match(r'https://menu\d*\.restaurantguru\.com/',url):continue
  if url not in seen:seen.add(url);images.append({'photo':url,'source':link,'caption':alt})
 return images

class Discovery:
 def __init__(self,rows,root):
  self.rows=rows;self.root=pathlib.Path(root);self.root.mkdir(exist_ok=True,parents=True);self.fetch=Sources(self.root/'pages',min_delay=1);self.lock=threading.Lock();self.images={};self.ratings={};self.done=set();self.matched=set();self.considered=set();self.errors=0
  self.by_alias={}
  for row in rows:
   for a in aliases(row):self.by_alias.setdefault(a,[]).append(row)
  for field in ['images','ratings']:
   p=self.root/(field+'.json')
   if p.exists():
    items=json.loads(p.read_text());setattr(self,field,{digest((i.get('photo') or i.get('id'))):i for i in items})
 def save(self):
  for field in ['images','ratings']:
   p=self.root/(field+'.json');temp=p.with_suffix('.tmp');temp.write_text(json.dumps(list(getattr(self,field).values()),ensure_ascii=False));temp.replace(p)
 def candidates(self,name,city):
  n=brand(name);parts=n.split();keys={' '.join(parts[:i]) for i in range(1,len(parts)+1)};matched={}
  for key in keys:
   for r in self.by_alias.get(key,[]):
    if r['city']==city and name_match(name,r):matched[r['key']]=r
  return list(matched.values())
 def restaurant(self,entry,city):
  link=entry['url']
  with self.lock:
   if link in self.considered:return
   self.considered.add(link)
  targets=self.candidates(entry['name'],city)
  if not targets:return
  try:
   detail=parse_detail(self.fetch.get(link),link)
   matches=[r for r in targets if name_match(detail['name'],r) and address_match(detail['address'],r,detail['geo'])]
   # Multiple matching branches remain ambiguous even if they share a brand.
   if len(matches)!=1:return
   r=matches[0];key=r['key']
   with self.lock:
    for observation in detail['ratings']:
     row={**observation,'id':'rating-'+digest(link+'|'+observation['platform']),'outlet_keys':[key],'city':city,'url':link,'checked':stamp(),'reported_by':'Restaurant Guru'}
     self.ratings[digest(row['id'])]=row
   images=menu_images(self.fetch.get(link+'/menu'),link+'/menu')
   with self.lock:
    self.matched.add(key)
    for image in images[:6]:
     image.update(outlets=[{'key':key,'name':r['name'],'city':city,'address':r['address']}],currency='SGD' if city=='Singapore' else 'MYR',source_kind='Public menu photo (Restaurant Guru)')
     self.images[digest(image['photo'])]=image
    self.save()
  except Exception:
   with self.lock:self.errors+=1
 def city(self,city,pages):
  for slug in CITY_ROOTS[city]:
   failures=0;seen_pages=set()
   for page in range(1,pages+1):
    link=ROOT+'/'+slug+('' if page==1 else '/'+str(page))
    try:entries=parse_index(self.fetch.get(link))
    except Exception:
     failures+=1
     if failures>=3:break
     continue
    if not entries:break
    sig=digest('|'.join(r['url'] for r in entries))
    if sig in seen_pages:break
    seen_pages.add(sig);failures=0
    with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:list(pool.map(lambda e:self.restaurant(e,city),entries))
    print(json.dumps({'city':city,'index':slug,'page':page,'matched_outlets':len(self.matched),'menu_images':len(self.images),'rating_observations':len(self.ratings),'unavailable':self.errors}),flush=True)
 def run(self,pages):
  with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
   list(pool.map(lambda city:self.city(city,pages),CITY_ROOTS))
  self.save()

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--live',required=True);ap.add_argument('--malaysia',required=True);ap.add_argument('--workdir',required=True);ap.add_argument('--pages',type=int,default=100);args=ap.parse_args()
 live=json.loads(pathlib.Path(args.live).read_text());my=json.loads(pathlib.Path(args.malaysia).read_text());rows={r['key']:r for r in live['outlets']+my['outlets']}
 Discovery(list(rows.values()),args.workdir).run(args.pages)
if __name__=='__main__':main()
