#!/usr/bin/env python3
"""Build a geographically checked Malaysian outlet snapshot from public indexes.
Requires beautifulsoup4; all raw source pages and output stay in the supplied workdir.
Cuisine suggestions and generated photographs are never imported as menus.
"""
import argparse,concurrent.futures,datetime as dt,hashlib,json,pathlib,re,threading,time,urllib.parse,urllib.request,urllib.robotparser
from bs4 import BeautifulSoup

ROOT='https://carimakanhalal.com'
REGIONS={'Johor Bahru':'johor','Kuala Lumpur':'kuala-lumpur','Penang':'pulau-pinang'}
FAST=re.compile(r"\b(?:KFC|McDonald'?s?|Burger King|4Fingers|Jinjja|Chic[- ]?A[- ]?Boo|Popeyes|Texas Chicken|Subway|MOS Burger|Long John Silver|A&W|Wendy'?s?|Marrybrown|Domino'?s?|Pizza Hut|Jollibee|Five Guys|Shake Shack|Wingstop|NeNe ?Chicken|KyoChon|Arnold'?s?|Canadian (?:2 For 1 )?Pizza|Pezzo|Fried Chicken Master)\b",re.I)
INTERNAL=re.compile(r'\b(?:central kitchen|butchery|hospital|dietetics|food services department|processing|manufacturing|production|warehouse|katering|catering|kilang|dapur berpusat|staff cafeteria|main kitchen|cold kitchen|hot kitchen|pastry|beverage counter|banquet|butcher|in room dining|room service|western kitchen|chinese kitchen|malay kitchen|commissary|dapur utama|dapur hotel|pastri|butler pantry|all day dining kitchen)\b',re.I)
JB=re.compile(r'johor bah?ru|johor bharu|iskandar puteri|nusajaya|skudai|masai|gelang patah|ulu tiram|pasir gudang',re.I)

def stamp():return dt.datetime.now(dt.timezone.utc).isoformat(timespec='seconds')
def digest(s):return hashlib.sha256(s.encode()).hexdigest()
def norm(s):return re.sub(r'[^\w]+',' ',s.lower()).strip()
def geo_ok(city,address,geo):
 a=address.lower();lat=geo.get('latitude');lon=geo.get('longitude')
 if not isinstance(lat,(int,float)) or not isinstance(lon,(int,float)):return False
 if city=='Johor Bahru':return bool(JB.search(a)) and not re.search(r'\b(kulai|senai|pontian|mersing|muar|batu pahat|kluang)\b',a) and 1.35<=lat<=1.75 and 103.45<=lon<=104.02
 if city=='Kuala Lumpur':return bool(re.search(r'kuala lumpur|\b(?:5\d{4}|60000)\b',a)) and not re.search(r'\b(selangor|putrajaya|petaling jaya|subang jaya|kajang|puchong|shah alam|bangi|cyberjaya)\b',a) and 3.03<=lat<=3.30 and 101.60<=lon<=101.80
 return bool(re.search(r'pulau pinang|penang|\b1[0-4]\d{3}\b',a)) and not re.search(r'\b(kedah|perak|selangor)\b',a) and 4.99<=lat<=5.61 and 100.13<=lon<=100.63

def ld_nodes(v):
 if isinstance(v,list):
  for x in v:yield from ld_nodes(x)
 elif isinstance(v,dict):
  if '@type' in v:yield v
  for x in v.values():yield from ld_nodes(x)

def parse_outlet(body,url,city):
 soup=BeautifulSoup(body,'html.parser');nodes=[]
 for script in soup.select('script[type="application/ld+json"]'):
  try:nodes.extend(ld_nodes(json.loads(script.get_text())))
  except (ValueError,TypeError):pass
 for node in nodes:
  if node.get('@type')!='Restaurant':continue
  name=node.get('name','').strip();address=node.get('address',{}).get('streetAddress','').strip();geo=node.get('geo') or {};cert=node.get('hasCertification') or {}
  if not name or FAST.search(name) or INTERNAL.search(name) or not geo_ok(city,address,geo):continue
  expiry=cert.get('expires','')
  today=dt.datetime.now(dt.timezone(dt.timedelta(hours=8))).date().isoformat()
  if expiry and expiry[:10]<today:continue
  number=cert.get('certificationIdentification','')
  if not number:continue
  key='my|'+city+'|'+digest(number+'|'+norm(address))
  return {'key':key,'name':name,'city':city,'address':address,'number':number,'latitude':geo['latitude'],'longitude':geo['longitude'],'brand':(node.get('brand') or {}).get('name',''),'source':url,'source_kind':'Independent mirror of JAKIM directory (CariMakanHalal)','certification_url':cert.get('url'),'certificate_expires':expiry,'first_seen':stamp(),'last_seen':stamp(),'geographic_scope':'Johor Bahru district / metropolitan area' if city=='Johor Bahru' else 'Penang state (island and mainland)' if city=='Penang' else 'Kuala Lumpur city','claim':'Certification reported by an independent JAKIM mirror; confirm current certificate with JAKIM.'}
 return None

class Collector:
 def __init__(self,workdir):
  self.root=pathlib.Path(workdir);self.root.mkdir(parents=True,exist_ok=True);self.lock=threading.Lock();self.next=0;self.robots={}
 def get(self,url):
  path=self.root/(digest(url)+'.html')
  if path.exists():return path.read_bytes()
  origin='https://'+urllib.parse.urlparse(url).netloc
  if origin not in self.robots:
   rp=urllib.robotparser.RobotFileParser(origin+'/robots.txt');rp.read();self.robots[origin]=rp
  if not self.robots[origin].can_fetch('PersonalFoodDiscovery',url):raise ValueError('robots policy excludes source')
  with self.lock:
   delay=max(0,self.next-time.monotonic());time.sleep(delay);self.next=time.monotonic()+0.5
  req=urllib.request.Request(url,headers={'User-Agent':'PersonalFoodDiscovery/1.0 (public directories; low frequency)'})
  with urllib.request.urlopen(req,timeout=18) as r:
   data=r.read(6_000_001)
  if len(data)>6_000_000:raise ValueError('source exceeds 6 MB')
  path.write_bytes(data);return data
 def city(self,city,target):
  url=ROOT+'/kawasan/'+REGIONS[city];body=self.get(url);soup=BeautifulSoup(body,'html.parser');candidates={}
  for a in soup.select('li a[href^="/restoran/"]'):
   name=a.get_text(' ',strip=True);p=a.parent.find('p');address=p.get_text(' ',strip=True) if p else ''
   if FAST.search(name) or INTERNAL.search(name):continue
   link=ROOT+a['href'];candidates[link]=(name,address)
  def order(url):
   n,a=candidates[url];priority=0 if city!='Johor Bahru' or JB.search(n+' '+a) else 1
   return priority,digest(url)
  records={};failures=0;examined=0
  for link in sorted(candidates,key=order):
   if len(records)>=target:break
   examined+=1
   try:r=parse_outlet(self.get(link),link,city)
   except Exception:failures+=1;continue
   if r:records[r['key']]=r
   if examined%50==0:print(json.dumps({'city':city,'checked':examined,'accepted':len(records),'failed':failures}),flush=True)
  print(json.dumps({'city':city,'checked':examined,'accepted':len(records),'failed':failures,'complete':len(records)>=target}),flush=True)
  return list(records.values())

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--workdir',required=True);ap.add_argument('--out',required=True);ap.add_argument('--per-city',type=int,default=300);args=ap.parse_args()
 if not 1<=args.per_city<=500:raise ValueError('per-city must be 1..500')
 collector=Collector(args.workdir);rows=[]
 with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
  futures={pool.submit(collector.city,city,args.per_city):city for city in REGIONS}
  for future in concurrent.futures.as_completed(futures):
   rows+=future.result();pathlib.Path(args.out).write_text(json.dumps({'outlets':rows,'menus':[],'ratings':[],'generated':stamp()},ensure_ascii=False,indent=2))
 print('Snapshot saved:',len(rows),'distinct geographically checked outlets',flush=True)
if __name__=='__main__':main()
