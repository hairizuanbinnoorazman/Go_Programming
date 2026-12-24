#!/usr/bin/env python3
"""Build a geographically checked Malaysian outlet snapshot from public indexes.
Requires beautifulsoup4; all raw source pages and output stay in the supplied workdir.
Cuisine suggestions and generated photographs are never imported as menus.
"""
import argparse,os,concurrent.futures,datetime as dt,hashlib,json,pathlib,re,threading,time,urllib.parse,urllib.request,urllib.robotparser
from bs4 import BeautifulSoup
from public_sources import Sources,address_match

ROOT='https://carimakanhalal.com'
REGIONS={'Johor Bahru':'johor','Kuala Lumpur':'kuala-lumpur','Penang':'pulau-pinang'}
FAST=re.compile(r"\b(?:KFC|McDonald'?s?|Burger King|4Fingers|Jinjja|Chic[- ]?A[- ]?Boo|Popeyes|Texas Chicken|Subway|MOS Burger|Long John Silver|A&W|Wendy'?s?|Marrybrown|Domino'?s?|Pizza Hut|Jollibee|Five Guys|Shake Shack|Wingstop|NeNe ?Chicken|KyoChon|Arnold'?s?|Canadian (?:2 For 1 )?Pizza|Pezzo|Fried Chicken Master)\b",re.I)
INTERNAL=re.compile(r'\b(?:central kitchen|butchery|hospital|dietetics|food services department|processing|manufacturing|production|warehouse|katering|catering|kilang|dapur berpusat|staff cafeteria|main kitchen|cold kitchen|hot kitchen|pastry|beverage counter|banquet|butcher|in room dining|room service|western kitchen|chinese kitchen|malay kitchen|commissary|dapur utama|dapur hotel|pastri|butler pantry|all day dining kitchen|jabatan dietetik dan sajian|co[- ]workers restaurant|rejimen kor polis tentera|ultra clean technology|renesas electronics|benchmark electronics|osram opto semiconductors|tf amd microelectronics|western digital \(sandisk|micron memory malaysia|jabil circuit|kantin sekolah|kantin srab|dewan selera maktab|universiti teknologi malaysia|university (?:of )?malaya|universiti malaya|ucsi university|international islamic university|universiti islam antarabangsa)\b',re.I)
JB=re.compile(r'johor bah?ru|johor bharu|iskandar puteri|nusajaya|skudai|masai|gelang patah|ulu tiram|pasir gudang',re.I)

def write_private_json(path,data):
 path=pathlib.Path(path);fd=os.open(path,os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600);os.chmod(path,0o600)
 with os.fdopen(fd,'w') as handle:json.dump(data,handle,ensure_ascii=False,indent=2)

def stamp():return dt.datetime.now(dt.timezone.utc).isoformat(timespec='seconds')
def digest(s):return hashlib.sha256(s.encode()).hexdigest()
def norm(s):return re.sub(r'[^\w]+',' ',s.lower()).strip()
def geo_ok(city,address,geo):
 a=address.lower();lat=geo.get('latitude');lon=geo.get('longitude')
 if not isinstance(lat,(int,float)) or not isinstance(lon,(int,float)):return False
 if city=='Johor Bahru':return bool(JB.search(a)) and not re.search(r'\b(kulai|senai|pontian|mersing|muar|batu pahat|kluang)\b',a) and 1.35<=lat<=1.75 and 103.45<=lon<=104.02
 if city=='Kuala Lumpur':return bool(re.search(r'kuala lumpur|\b(?:5\d{4}|60000)\b',a)) and not re.search(r'\b(selangor|putrajaya|petaling jaya|subang jaya|kajang|puchong|shah alam|bangi|cyberjaya)\b',a) and 3.03<=lat<=3.30 and 101.60<=lon<=101.80
 return bool(re.search(r'pulau pinang|penang|\b1[0-4]\d{3}\b',a)) and not re.search(r'(?:^|,)\s*(?:kedah|perak|selangor)(?:\s+darul\s+\w+)?(?:\s*,?\s*malaysia)?\s*$',a) and 4.99<=lat<=5.61 and 100.13<=lon<=100.63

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
  if not name or INTERNAL.search(name) or not geo_ok(city,address,geo):continue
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
   if INTERNAL.search(name):continue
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

def listing_outlets(body,url,city,existing):
 listings=json.loads(body)
 if not isinstance(listings,list) or not listings:raise ValueError('Empty or invalid public listing feed')
 prior={r['key']:r for r in existing};rows={}
 for item in listings:
  name=item['name'].rsplit(', (',1)[0].strip();address=item['address'];number=item['comp_code']
  expiry=dt.datetime.strptime(item['expiry'],'%d/%m/%Y').date().isoformat()
  geo={'latitude':item['lat'],'longitude':item['lng']}
  today=dt.datetime.now(dt.timezone(dt.timedelta(hours=8))).date().isoformat()
  if INTERNAL.search(name) or not geo_ok(city,address,geo) or expiry<today:continue
  key='my|'+city+'|'+digest(number+'|'+norm(address));old=prior.get(key,{})
  rows[key]={'key':key,'name':old.get('name',name),'city':city,'address':old.get('address',address),'number':number,'latitude':item['lat'],'longitude':item['lng'],'brand':item.get('brand',''),'source':old.get('source',url),'source_kind':'Independent mirror of JAKIM directory (CariMakanHalal)','certification_url':'https://www.halal.gov.my/directory/slm_viewdetail.php?comp_code='+number,'certificate_expires':expiry,'first_seen':old.get('first_seen',stamp()),'last_seen':stamp(),'claim':'Certification reported by an independent JAKIM mirror; confirm current certificate with JAKIM.'}
  for field in ('duplicate_of','alias_outlet_keys','identity_review','excluded_reason','exclusion_evidence','public_access','public_access_evidence'):
   if field in old:rows[key][field]=old[field]
 return list(rows.values())

def publisher_same_branch(a,b):
 if a['city']!=b['city']:return False
 an,bn=norm(a['name']),norm(b['name']);same=an==bn or len(an)>=6 and bn.startswith(an+' ') or len(bn)>=6 and an.startswith(bn+' ')
 if not same:return False
 if norm(a['address'])==norm(b['address']):return True
 try:near=abs(float(a['latitude'])-float(b['latitude']))<0.0005 and abs(float(a['longitude'])-float(b['longitude']))<0.0005
 except (KeyError,ValueError,TypeError):near=False
 return near and address_match(a['address'],b)

def publisher_claim_row(node,url,city,provider,labels=None,latest=''):
 name=str(node.get('name') or '').strip();geo=node.get('geo') or {'latitude':node.get('latitude'),'longitude':node.get('longitude')};a=node.get('address') or ''
 address=', '.join(str(a.get(k)) for k in ['streetAddress','addressLocality','postalCode','addressRegion'] if a.get(k)) if isinstance(a,dict) else a.strip()
 if not name or not address or INTERNAL.search(name) or not geo_ok(city,address,geo) or node.get('is_business_closed'):return None
 if provider=='Foodyas':
  street=a.get('streetAddress','') if isinstance(a,dict) else address
  if len(street)<8 or not re.search(r'\b(jalan|jln|lorong|lrg|lebuh|persiaran|taman|kampung|kompleks|mall|lot|pusat|medan|dataran|lebuhraya|gurney|road|street|gerai|halaman|pengkalan|lengkok|hilir|pasar)\b|\bPT\s+\d{3,}\b',street,re.I):return None
  claim='Listed in Foodyas Halal Restaurant category; publisher classification, not verified halal certification. Confirm suitability with the restaurant.';kind='Publisher halal category (Foodyas)';basis='Publisher halal category; certification unverified';tag='foodyas'
 else:
  labels=labels or [];allowed={'Halal certified','Halal ingredients used','Muslim owned','Muslim friendly','Halal certified kitchen'}
  if any('alcohol' in s.lower() for s in labels):return None
  labels=[s for s in labels if s in allowed]
  if not labels:return None
  claim='HHWT publisher labels: '+', '.join(labels)+'. Publisher claim only; current halal certification has not been independently verified. Confirm suitability with the restaurant.';kind='Publisher halal-status claim (Have Halal Will Travel)';basis='; '.join(labels);tag='hhwt'
 return {'key':'my|'+city+'|'+tag+'|'+digest(url),'name':name,'city':city,'address':address,'latitude':geo['latitude'],'longitude':geo['longitude'],'source':url,'source_kind':kind,'claim':claim,'halal_basis':basis,'first_seen':stamp(),'last_seen':stamp(),'publisher_latest_post':latest,'publisher_updated':node.get('updated_at'),'operator_reference':node.get('website') or node.get('url'),'google_place_id':node.get('place_id_google')}

def collect_publisher(fetch,source,existing):
 city=source['city'];provider=source['provider'];candidates={};skipped=source.get('skip_urls',{});failed=0;prior={r['source']:r for r in existing};rows=[]
 if provider=='Foodyas':
  for url in source.get('profile_claims',{}):
   parsed=urllib.parse.urlparse(url)
   if parsed.scheme=='https' and parsed.netloc=='www.foodyas.com' and parsed.path.startswith('/MY/'):candidates[url]=None
 if provider=='HHWT':
  page=1;pages=1;base=urllib.parse.urlparse(source['listings_url'])
  while page<=min(pages,25):
   query=dict(urllib.parse.parse_qsl(base.query));query['page']=str(page);url=urllib.parse.urlunparse(base._replace(query=urllib.parse.urlencode(query)))
   data=json.loads(fetch.get(url));pages=int(data.get('page_count',1))
   for venue in data.get('venues',[]):
    slug=venue.get('slug');url='https://www.havehalalwilltravel.com/halal-restaurants/detail/'+urllib.parse.quote(slug or '')
    if slug and not venue.get('is_business_closed') and url not in skipped:candidates[url]=slug
   page+=1
 else:
  pending=list(source.get('category_urls') or [source['url']]);seen=set()
  while pending and len(seen)<100:
   page=pending.pop(0)
   if page in seen:continue
   seen.add(page)
   try:body=fetch.get(page)
   except Exception as e:
    failed+=1
    if '429' in str(e):break
    continue
   soup=BeautifulSoup(body,'html.parser')
   for a in soup.select('a[href]'):
    url=urllib.parse.urljoin(page,a['href'])
    if re.search(r'/genre/193694197335994/Halal(?:\+|%2B)Restaurant/\d+$',url) and url not in seen:pending.append(url)
    if re.match(r'https://www.foodyas.com/MY/[^/]+/\d{10,}/[^/]+$',url) and url not in skipped:candidates[url]=None
 for checked,(url,slug) in enumerate(candidates.items(),1):
  try:
   if provider=='HHWT':
    raw=json.loads(fetch.get('https://hhwt-admin.havehalalwilltravel.com/api/tribes/venue-detail/?venue_slug='+urllib.parse.quote(slug)));node=raw.get('data') or {};row=publisher_claim_row(node,url,city,provider,[x.get('name','') for x in node.get('dietary_status',[])])
   else:
    soup=BeautifulSoup(fetch.get(url),'html.parser');text=soup.get_text(' ',strip=True)
    categories=[x for heading in soup.find_all(['h3','h4']) if heading.get_text(' ',strip=True)=='Category' for x in heading.parent.select('a[href*="/genre/193694197335994/"]')]
    reviewed=source.get('profile_claims',{}).get(url,'');meta=soup.select_one('meta[property="og:description"]');bio=meta.get('content','') if meta else '';scoped=len(reviewed.strip())>=10 and ' '.join(reviewed.lower().split()) in ' '.join(bio.lower().split())
    if not (categories or scoped) or re.search(r'permanently closed|telah ditutup|tutup kekal|non[- ]halal|serves alcohol|alcohol (?:is )?served|home[- ]based|delivery[- ]only|cloud kitchen|catering[- ]only|by appointment only',text,re.I):continue
    latest=max((dt.datetime.strptime(x,'%d/%m/%Y').date().isoformat() for x in re.findall(r'\b\d{2}/\d{2}/20\d{2}\b',text)),default='')
    cutoff=(dt.datetime.now(dt.timezone.utc).date()-dt.timedelta(days=731)).isoformat()
    if latest and latest<cutoff:continue
    if not categories and not latest:continue
    nodes=[]
    for script in soup.select('script[type="application/ld+json"]'):
     try:nodes+=list(ld_nodes(json.loads(script.get_text())))
     except (ValueError,TypeError):pass
    node=next((n for n in nodes if n.get('@type') in ('Restaurant','CafeOrCoffeeShop','FastFoodRestaurant','Bakery','IceCreamShop')), {})
    if not node.get('openingHoursSpecification') and not node.get('telephone'):continue
    row=publisher_claim_row(node,url,city,provider,latest=latest)
    if row and not categories:row.update(source_kind='Scoped venue halal declaration published by Foodyas',claim="This venue's own published profile declares: "+reviewed+'. Attributed declaration only; not independently verified halal certification. Confirm current suitability with the restaurant.',halal_basis='Reviewed scoped profile declaration; certification unverified',reviewed_profile_claim=reviewed)
   if not row:continue
   old=prior.get(url)
   if old:
    for field in ('key','name','address','first_seen','duplicate_of','alias_outlet_keys','identity_review','excluded_reason','exclusion_evidence','public_access','public_access_evidence'):
     if field in old:row[field]=old[field]
   if any(r['key']!=row['key'] and publisher_same_branch(row,r) for r in existing+rows):continue
   rows.append(row)
  except Exception as e:
   failed+=1
   if '429' in str(e):break
  if checked%30==0:print(json.dumps({'city':city,'provider':provider,'checked':checked,'accepted':len(rows),'failed':failed}),flush=True)
 return rows

def collect_overture_dataset(workdir,known_ids=None):
 """Read public metadata and bounded regional row-group byte ranges, never global files.
 Optional CLI dependencies: boto3 and pyarrow. No cloud credentials or paid API.
 """
 import io,os,struct
 import boto3,pyarrow.parquet as pq
 from botocore import UNSIGNED
 from botocore.client import Config
 root=pathlib.Path(workdir);root.mkdir(parents=True,exist_ok=True);root.chmod(0o700)
 s3=boto3.client('s3',region_name='us-west-2',config=Config(signature_version=UNSIGNED,max_pool_connections=4,connect_timeout=5,read_timeout=15,retries={'max_attempts':2}))
 bucket='overturemaps-us-west-2';listing=s3.list_objects_v2(Bucket=bucket,Prefix='release/',Delimiter='/',MaxKeys=1000);releases=sorted(x['Prefix'] for x in listing.get('CommonPrefixes',[]) if re.fullmatch(r'release/20\d{2}-\d{2}-\d{2}\.\d+/',x['Prefix']))
 if not releases:raise ValueError('No public Overture release found')
 release=releases[-1];response=s3.list_objects_v2(Bucket=bucket,Prefix=release+'theme=places/type=place/',MaxKeys=1000)
 if response.get('IsTruncated'):raise ValueError('Unexpected unbounded places file listing')
 files=[x for x in response.get('Contents',[]) if x['Key'].endswith('.parquet')]
 bounds={'Johor Bahru':(103.45,1.35,104.02,1.75),'Kuala Lumpur':(101.60,3.03,101.80,3.30),'Penang':(100.13,4.99,100.63,5.61),'Singapore':(103.58,1.13,104.10,1.49)}
 metadata_bytes=0;data_bytes=0;candidates=[];websites=[]
 for entry in files:
  key=entry['Key'];footer_path=root/(digest(key)+'.footer')
  if footer_path.exists():footer=footer_path.read_bytes()
  else:
   tail=s3.get_object(Bucket=bucket,Key=key,Range='bytes=-8')['Body'].read();length=struct.unpack('<I',tail[:4])[0]
   if length>8_000_000 or metadata_bytes+length>80_000_000:raise ValueError('Overture metadata transfer cap exceeded')
   footer=s3.get_object(Bucket=bucket,Key=key,Range='bytes=-'+str(length+8))['Body'].read();footer_path.write_bytes(footer)
  metadata_bytes+=len(footer)
  if metadata_bytes>80_000_000:raise ValueError('Overture metadata cap exceeded')
  meta=pq.read_metadata(io.BytesIO(b'PAR1'+footer));names=[meta.row_group(0).column(i).path_in_schema for i in range(meta.num_columns)];ix=names.index('bbox.xmin');iy=names.index('bbox.ymin');groups=[];ranges={}
  for i in range(meta.num_row_groups):
   group=meta.row_group(i);xs=group.column(ix).statistics;ys=group.column(iy).statistics
   if not xs or not ys or not any(xs.max>=w and xs.min<=e and ys.max>=so and ys.min<=n for w,so,e,n in bounds.values()):continue
   starts=[offset for k in range(meta.num_columns) for offset in [group.column(k).dictionary_page_offset,group.column(k).data_page_offset] if offset is not None and offset>=4];start=min(starts);end=max((group.column(k).dictionary_page_offset or group.column(k).data_page_offset)+group.column(k).total_compressed_size for k in range(meta.num_columns));groups.append(i);ranges[i]=(start,end)
  if not groups:continue
  estimate=sum(b-a for a,b in ranges.values())
  if data_bytes+estimate>230_000_000:raise ValueError('Overture bounded regional transfer cap exceeded')
  data_bytes+=estimate;sparse=root/(digest(key)+'.regional.parquet');done_path=root/(digest(key)+'.groups.json');done=set(json.loads(done_path.read_text()) if done_path.exists() else []);fd=os.open(sparse,os.O_CREAT|os.O_RDWR,0o600);os.ftruncate(fd,entry['Size']);os.pwrite(fd,b'PAR1',0);os.pwrite(fd,footer,entry['Size']-len(footer));lock=threading.Lock()
  def fetch_group(i):
   if i in done:return
   start,end=ranges[i];body=s3.get_object(Bucket=bucket,Key=key,Range=f'bytes={start}-{end-1}')['Body'].read()
   if len(body)!=end-start:raise ValueError('Incomplete public Parquet range')
   os.pwrite(fd,body,start)
   with lock:done.add(i);done_path.write_text(json.dumps(sorted(done)))
  try:
   with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:list(pool.map(fetch_group,groups))
  finally:os.close(fd)
  parquet=pq.ParquetFile(sparse)
  for batch in parquet.iter_batches(batch_size=512,row_groups=groups,columns=['id','names','bbox','confidence','websites','phones','socials','addresses','sources','operating_status','basic_category','taxonomy'],use_threads=False):
   for item in batch.to_pylist():
    lon,lat=item['bbox']['xmin'],item['bbox']['ymin'];tax=item.get('taxonomy') or {};categories=[tax.get('primary')]+(tax.get('alternates') or [])+(tax.get('hierarchy') or []);row={**item,'name':item['names']['primary'],'latitude':lat,'longitude':lon,'release':release,'_source_file':key};city=next((c for c,(w,so,e,n) in bounds.items() if c!='Singapore' and w<=lon<=e and so<=lat<=n),None)
    if city and ('halal_restaurant' in categories or item['id'] in (known_ids or set())):row['_city']=city;candidates.append(row)
    w,so,e,n=bounds['Singapore']
    if w<=lon<=e and so<=lat<=n and item.get('websites') and any(c in categories for c in ['restaurant','cafe','bakery','fast_food_restaurant','food_court']):websites.append(row)
 (root/'overture-halal-my.json').write_text(json.dumps(candidates,ensure_ascii=False,indent=2));(root/'overture-sg-websites.json').write_text(json.dumps(websites,ensure_ascii=False,indent=2));(root/'overture-transfer-audit.json').write_text(json.dumps({'release':release,'metadata_bytes':metadata_bytes,'bounded_regional_bytes':data_bytes,'note':'SG records are website-enrichment leads only and never establish halal suitability.'},indent=2));print(json.dumps({'provider':'Overture','release':release,'halal_MY_candidates':len(candidates),'SG_website_leads':len(websites),'metadata_bytes':metadata_bytes,'bounded_regional_bytes':data_bytes}),flush=True)
 return candidates

def overture_outlet_rows(candidates,existing,sources,workdir):
 accepted=[];audit={'duplicates':[],'held':[],'rejected':[]};region={'MY-07':'Pulau Pinang','MY-14':'Kuala Lumpur','MY-01':'Johor'};reviewed={}
 for source in sources:reviewed.update(source.get('overture_review_holds',{}))
 street=re.compile(r'\b(jalan|jln|lorong|lrg|lebuh|lebuhraya|lengkok|lintang|halaman|hilir|pengkalan|persiaran|taman|kampung|medan|kompleks|pusat|gerai|no\.?|lot|road|street|mall|plaza|dataran|pasar|bazaar|quay|beach|commercial|gurney|selera)\b',re.I)
 def source_ids(row):
  ids={(x.get('dataset'),str(x.get('record_id'))) for x in row.get('source_observations') or [] if x.get('record_id')};match=re.search(r'/MY/[^/]+/(\d{10,})/',row.get('source',''))
  if match:ids.add(('meta',match.group(1)))
  return ids
 for item in candidates:
  city=item['_city'];name=item['name'].strip();tax=item.get('taxonomy') or {};categories=[tax.get('primary')]+(tax.get('alternates') or [])+(tax.get('hierarchy') or [])
  if city=='Kuala Lumpur':continue # Existing KL target is already met; prioritize missing public branches.
  reason=reviewed.get(item['id'])
  if reason:audit['held'].append([name,reason,item['id']]);continue
  if 'halal_restaurant' not in categories or item.get('operating_status') in ['closed','permanently_closed'] or any(c in categories for c in ['bar','pub','liquor_store','school','cafeteria']):audit['rejected'].append([name,'missing explicit halal category, closure or contradiction']);continue
  if (item.get('confidence') or 0)<.7:audit['held'].append([name,'low existence confidence',item['id']]);continue
  a=next((a for a in item.get('addresses') or [] if a.get('country')=='MY' and a.get('freeform')),None)
  if not a:audit['held'].append([name,'missing complete street/premise identity',item['id']]);continue
  address=', '.join(str(region.get(a.get(k),a.get(k))).strip() for k in ['freeform','locality','postcode','region'] if a.get(k));geo={'latitude':item['latitude'],'longitude':item['longitude']};clean=re.sub(r'\b(?:jalan|jln|lengkok|road)\s+(?:free\s+)?school\b','',address,flags=re.I)
  if INTERNAL.search(name) or re.search(r'\b(sekolah|primary school|secondary school|high school|international school|school canteen|ite college|polytechnic|kolej|kampus|university of|universiti teknologi|universiti malaya|maktab)\b',clean,re.I) or not geo_ok(city,address,geo):audit['rejected'].append([name,'internal/school or geographic evidence conflict',address]);continue
  if len(a['freeform'])<8 or not street.search(a['freeform']):audit['held'].append([name,'incomplete street/premise identity',address]);continue
  posts=re.findall(r'\b\d{5}\b',address)
  if city=='Johor Bahru' and posts and not any(re.fullmatch(r'(?:79[0-3]|80\d|81\d)\d{2}',p) for p in posts):audit['held'].append([name,'postcode conflicts with JB city geography',address]);continue
  observations=item.get('sources') or [];provider=next((x.get('dataset') for x in observations if x.get('property')==''),'Overture');meta=next((str(x['record_id']) for x in observations if x.get('dataset')=='meta' and x.get('record_id')),None);fsq=next((str(x['record_id']) for x in observations if x.get('dataset')=='Foursquare' and x.get('record_id')),None);links=[u for u in item.get('socials') or [] if u.startswith('http')];url='https://foursquare.com/v/'+fsq if fsq else links[0] if links else 'https://www.facebook.com/'+meta if meta else 'https://explore.overturemaps.org/'
  row={'key':'my|'+city+'|overture|'+item['id'],'name':name,'city':city,'address':address,'latitude':item['latitude'],'longitude':item['longitude'],'source':url,'source_kind':'Publisher halal category ('+provider+' via Overture Maps)','claim':'Overture Maps lists this place in the explicit halal_restaurant category (source provider: '+provider+'). Publisher classification only; not independently verified halal certification or a guarantee of current opening. Confirm suitability and access with the restaurant.','halal_basis':provider+'/Overture explicit halal_restaurant category; certification unverified','first_seen':stamp(),'last_seen':stamp(),'publisher_place_id':meta,'overture_id':item['id'],'overture_release':item['release'].removeprefix('release/').rstrip('/'),'existence_confidence':item['confidence'],'operating_status':item.get('operating_status'),'operator_websites':item.get('websites') or [],'phones':item.get('phones') or [],'source_observations':observations,'source_licenses':sorted(set(x['license'] for x in observations if x.get('license'))),'observation_note':'Observed in the published dataset; provider update_time is not a fresh site visit.'}
  own=next((r for r in existing if r['key']==row['key']),None)
  if own:
   for field in ('name','address','first_seen','duplicate_of','alias_outlet_keys','identity_review','excluded_reason','exclusion_evidence','public_access','public_access_evidence'):
    if field in own:row[field]=own[field]
  identities=source_ids(row);matches=[old['key'] for old in existing+accepted if old['key']!=row['key'] and old['city']==city and (bool(identities&source_ids(old)) or publisher_same_branch(row,old))]
  if matches:audit['duplicates'].append({'row':row,'existing_keys':matches});continue
  accepted.append(row)
 pathlib.Path(workdir,'overture-vetting-audit.json').write_text(json.dumps(audit,ensure_ascii=False,indent=2));return accepted

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--workdir',required=True);ap.add_argument('--out',required=True);ap.add_argument('--per-city',type=int,help='Override configured restaurant targets');ap.add_argument('--live');ap.add_argument('--overture-known-only',action='store_true',help='With --overture and --live, refresh only preexisting reviewed GERS identities; new or changed candidates are review-only');ap.add_argument('--overture',action='store_true',help='Run bounded optional Overture bootstrap only (requires boto3 and pyarrow; not a scheduled native source)');ap.add_argument('--sources',default=str(pathlib.Path(__file__).resolve().parents[1]/'discovery-sources.json'));args=ap.parse_args()
 if args.overture_known_only and not args.overture:raise ValueError('--overture-known-only requires --overture')
 if args.per_city is not None and not 0<=args.per_city<=5000:raise ValueError('per-city must be 0..5000')
 existing=json.loads(pathlib.Path(args.live).read_text())['outlets'] if args.live else []
 sources=json.loads(pathlib.Path(args.sources).read_text())
 if args.overture:
  if args.overture_known_only and not args.live:raise ValueError('--overture-known-only requires a complete existing catalogue via --live')
  known={r['overture_id']:r for r in existing if r.get('overture_id') and r['key']=='my|'+r['city']+'|overture|'+r['overture_id']};candidates=collect_overture_dataset(args.workdir,set(known));rows=overture_outlet_rows(candidates,existing,sources,args.workdir);review=[];held=[];closures=[]
  if args.overture_known_only:
   by_id={r['id']:r for r in candidates};safe=[];iso={'MY-07':'Pulau Pinang','MY-14':'Kuala Lumpur','MY-01':'Johor'}
   for row in rows:
    old=known.get(row['overture_id']);raw=by_id[row['overture_id']]
    if not old:review.append(row);continue
    address=next((a for a in raw.get('addresses') or [] if a.get('country')=='MY' and a.get('freeform')),None);full=', '.join(str(iso.get(address.get(k),address.get(k))).strip() for k in ['freeform','locality','postcode','region'] if address.get(k)) if address else ''
    if norm(raw['name'])!=norm(old['name']) or norm(full)!=norm(old['address']):held.append({'gers_id':row['overture_id'],'reason':'Known source branch name/address changed; manual identity review required'});continue
    row['overture_review_baseline']={field:old.get(field) for field in ('duplicate_of','alias_outlet_keys','identity_review','excluded_reason','exclusion_evidence','public_access','public_access_evidence')};safe.append(row)
   for gers,old in known.items():
    raw=by_id.get(gers)
    if not raw or raw.get('operating_status') not in ['closed','permanently_closed']:continue
    a=next((a for a in raw.get('addresses') or [] if a.get('country')=='MY' and a.get('freeform')),None);full=', '.join(str(iso.get(a.get(k),a.get(k))).strip() for k in ['freeform','locality','postcode','region'] if a.get(k)) if a else ''
    if norm(raw['name'])!=norm(old['name']) or norm(full)!=norm(old['address']):held.append({'gers_id':gers,'reason':'Closed source record has changed branch identity; manual review required'});continue
    closed=dict(old);closed['overture_review_baseline']={field:old.get(field) for field in ('duplicate_of','alias_outlet_keys','identity_review','excluded_reason','exclusion_evidence','public_access','public_access_evidence')};closed['excluded_reason']='Current Overture source explicitly reports this reviewed branch closed';closed['exclusion_evidence']={'url':old['source'],'release':raw['release'],'operating_status':raw['operating_status']};closed['last_seen']=stamp();closed['operating_status']=raw['operating_status'];closed['overture_release']=raw['release'].removeprefix('release/').rstrip('/');closures.append(closed)
   rows=safe+closures;pathlib.Path(args.workdir,'overture-review-only.json').write_text(json.dumps({'new_candidates':review,'changed_known':held,'known_not_seen':sorted(set(known)-set(by_id)),'known_not_refreshed':sorted(set(known)-{r['overture_id'] for r in rows})},ensure_ascii=False,indent=2))
  release=candidates[0]['release'].removeprefix('release/').rstrip('/') if candidates else '';report={'provider':'Overture','known_only':args.overture_known_only,'release':release,'checked':stamp(),'known_reviewed':len(known),'refreshed':len(rows),'new_review_only':len(review),'changed_known':len(held),'explicit_closures':len(closures),'known_not_refreshed':max(0,len(known)-sum(r.get('overture_id') in known for r in rows))}
  write_private_json(args.out,{'outlets':rows,'menus':[],'ratings':[],'generated':stamp(),'overture_refresh':report});print(json.dumps(report),flush=True);return
 fetch=Sources(args.workdir);publisher_fetch=Sources(str(pathlib.Path(args.workdir)/"foodyas"),min_delay=3);rows=[];report=[]
 def collect(source):
  city=source['city'];url=source.get('listings_url');target=args.per_city if args.per_city is not None else source.get('target',1000)
  if source.get('provider'):
   result=collect_publisher(publisher_fetch if source['provider']=='Foodyas' else fetch,source,existing)
  elif url:
   result=listing_outlets(fetch.get(url),url,city,existing)
  else:result=Collector(args.workdir).city(city,target or 5000)
  return result,{'city':city,'accepted':len(result),'target':target,'shortfall':max(0,target-len(result)),'complete':len(result)>=target,'source':url or source['url']}
 with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
  futures={pool.submit(collect,source):source['city'] for source in sources}
  for future in concurrent.futures.as_completed(futures):
   result,status=future.result();result=[r for r in result if not r.get('source_kind','').startswith('Publisher ') or not any(o['key']!=r['key'] and publisher_same_branch(r,o) for o in rows)];rows+=result;report.append(status);print(json.dumps(status),flush=True)
   output=pathlib.Path(args.out);temporary=output.with_suffix(output.suffix+'.tmp');temporary.write_text(json.dumps({'outlets':rows,'menus':[],'ratings':[],'generated':stamp(),'discovery_report':report},ensure_ascii=False,indent=2));temporary.replace(output)
 print('Snapshot saved:',len(rows),'distinct geographically checked outlets',flush=True)
if __name__=='__main__':main()
