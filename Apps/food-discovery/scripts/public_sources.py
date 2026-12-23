"""Bounded, robots-aware public-source fetching and branch matching helpers."""
import datetime as dt,hashlib,ipaddress,json,pathlib,re,threading,time,urllib.error,urllib.parse,urllib.request,urllib.robotparser
from bs4 import BeautifulSoup
AGENT='PersonalFoodDiscovery/1.0 (public menus and restaurant references; low frequency)'
def stamp():return dt.datetime.now(dt.timezone.utc).isoformat(timespec='seconds')
def digest(s):return hashlib.sha256(s.encode()).hexdigest()
def normalize(s):return ' '.join(''.join(c.lower() if c.isalnum() else ' ' for c in s.replace("'",'').replace('’','')).split())
def brand(s):
 s=re.sub(r'\b(?:singapore\s+)?pte\.?\s*ltd\.?|\bsdn\.?\s*bhd\.?',' ',s,flags=re.I)
 return normalize(s)
def public_url(url):
 u=urllib.parse.urlparse(url)
 if u.scheme not in ('http','https') or not u.hostname or u.username or u.hostname.lower() in ('localhost','metadata.google.internal'):raise ValueError('Expected a public HTTP(S) source')
 try:
  if not ipaddress.ip_address(u.hostname).is_global:raise ValueError('Non-public source address')
 except ValueError as e:
  if str(e)=='Non-public source address':raise
 return u
class PublicRedirect(urllib.request.HTTPRedirectHandler):
 def redirect_request(self,req,fp,code,msg,headers,newurl):
  public_url(newurl);return super().redirect_request(req,fp,code,msg,headers,newurl)
class Sources:
 def __init__(self,root,min_delay=0.5):
  self.root=pathlib.Path(root);self.root.mkdir(parents=True,exist_ok=True);self.root.chmod(0o700);self.minimum=min_delay;self.lock=threading.RLock();self.robots={};self.next={};self.opener=urllib.request.build_opener(PublicRedirect())
 def path(self,url):return self.root/(digest(url)+'.html')
 def request(self,url,limit=6_000_000):
  req=urllib.request.Request(url,headers={'User-Agent':AGENT})
  with self.opener.open(req,timeout=18) as r:
   public_url(r.url);body=r.read(limit+1)
  if len(body)>limit:raise ValueError('Source exceeds size limit')
  return body
 def get(self,url):
  u=public_url(url);path=self.path(url)
  if path.exists() and time.time()-path.stat().st_mtime<86400:return path.read_bytes()
  origin=u.scheme+'://'+u.netloc
  with self.lock:
   if origin not in self.robots:
    rp=urllib.robotparser.RobotFileParser(origin+'/robots.txt')
    try:rp.parse(self.request(origin+'/robots.txt',128_000).decode(errors='replace').splitlines())
    except urllib.error.HTTPError as e:
     if e.code==404:rp.parse(['User-agent: *','Allow: /'])
     else:raise
    self.robots[origin]=rp
   rp=self.robots[origin]
   if not rp.can_fetch('PersonalFoodDiscovery',url):raise ValueError('Source robots policy excludes this page')
   delay=max(self.minimum,rp.crawl_delay('PersonalFoodDiscovery') or 0)
   wait=max(0,self.next.get(origin,0)-time.monotonic());self.next[origin]=max(time.monotonic(),self.next.get(origin,0))+delay
  if wait:time.sleep(wait)
  body=self.request(url);path.write_bytes(body);return body

def ld_nodes(v):
 if isinstance(v,list):
  for x in v:yield from ld_nodes(x)
 elif isinstance(v,dict):
  if '@type' in v:yield v
  for x in v.values():yield from ld_nodes(x)

def jsonld(soup):
 for script in soup.select('script[type="application/ld+json"]'):
  try:yield from ld_nodes(json.loads(script.get_text()))
  except (ValueError,TypeError):pass

def aliases(r):
 values=[r['name']]
 if r.get('brand'):values.append(r['brand'])
 for raw in list(values):values.append(re.split(r'\s*[@(]',raw,maxsplit=1)[0])
 return {brand(v) for v in values if len(brand(v))>=5}

def name_match(name,r):
 n=brand(name)
 for a in aliases(r):
  if n==a or n.startswith(a+' ') or a.startswith(n+' '):return True
 return False

def address_match(address,r,geo=None):
 a=normalize(address);b=normalize(r['address'])
 if r['city']=='Singapore':
  pa=re.findall(r'\b\d{6}\b',a);pb=re.findall(r'\b\d{6}\b',b)
  if pa and pb:return bool(set(pa)&set(pb))
 pa=re.findall(r'\b\d{5}\b',a);pb=re.findall(r'\b\d{5}\b',b)
 if pa and pb and not set(pa)&set(pb):return False
 if geo and r.get('latitude') is not None:
  try:
   if abs(float(geo[0])-float(r['latitude']))<0.001 and abs(float(geo[1])-float(r['longitude']))<0.001:return True
  except (ValueError,TypeError):pass
 # Number and at least two street tokens, excluding broad city/postcode words.
 generic={'jalan','jln','road','street','singapore','malaysia','johor','bahru','bharu','kuala','lumpur','penang','pulau','pinang','ground','floor','level','lot','first','second','sdn','bhd','the','taman'}
 ta={t for t in a.split() if t not in generic and not t.isdigit()};tb={t for t in b.split() if t not in generic and not t.isdigit()}
 nums_a=set(re.findall(r'\b\d+[a-z]?\b',a));nums_b=set(re.findall(r'\b\d+[a-z]?\b',b))
 return bool(nums_a&nums_b) and len(ta&tb)>=2
