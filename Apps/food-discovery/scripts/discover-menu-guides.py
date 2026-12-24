#!/usr/bin/env python3
"""Find national menu guides for existing outlet brands, without fuzzy place joins.
Emits source configurations for review; it does not publish data or add outlets.
"""
import argparse,concurrent.futures,json,pathlib,re,urllib.parse,xml.etree.ElementTree as ET
from bs4 import BeautifulSoup
from public_sources import Sources,brand,digest
SEEDS=[('MYR','https://malaymenu.my/sitemap_index.xml'),('MYR','https://semakmenu.my/sitemap_index.xml'),('MYR','https://makanmenus.my/sitemap.xml'),('MYR','https://menuharga.my/sitemap_index.xml'),('SGD','https://menuprices.sg/sitemap_index.xml'),('SGD','https://menuzsg.com/sitemap_index.xml'),('SGD','https://menussingapore.com/sitemap_index.xml'),('SGD','https://www.sgmenuguide.com/sitemap_index.xml'),('SGD','https://halalcrowd.sg/sitemap.xml'),('MYR','https://semakmenu.my/'),('MYR','https://makanmenus.my/'),('MYR','https://menuharga.my/'),('SGD','https://menuprices.sg/'),('SGD','https://menuzsg.com/')]
GENERIC={'sushi','pasir gudang','singapore','restaurant','restoran','cafe','main kitchen','chicken rice','malay cuisine','indian cuisine','western cuisine','halal section','ready to eat corner','buffet','buffets','kitchen','coffee','tea','dessert','desserts','t cafe'}
HEADERS={'menu item','menu items','item','items','menu','drinks','drink','beverages','beverage','food','foods','product','products','pizza','pizzas','makanan','minuman','hidangan','nama menu','nama item'}

def compact(s):return re.sub(r'[^a-z0-9]','',brand(s))
def brand_aliases(r):
 value=r.get('brand') if r['city']!='Singapore' else r['name'];value=value or r['name'];n=brand(value)
 if n in GENERIC or (len(n)<5 and n not in {'kfc','paul'}):return []
 values={n}
 if n.startswith('the '):values.add(n[4:])
 if n.endswith(' malaysia'):values.add(n[:-9])
 if n.startswith('restoran '):values.add(n[9:])
 c=compact(n)
 # Exact directory brand identities whose legal names differ from guide titles.
 variants={'secretrecipecakescafe':{'secret recipe'},'nandoschickenlandmalaysia':{'nandos'},'dubuyo':{'dubuyo'},'teagardenrestaurant':{'tea garden'},'koithmalaysia':{'koi the'},'pizzahutrestaurants':{'pizza hut'},'mcdonaldss':{'mcdonalds'},'krispykremedoughnuts':{'krispy kreme'},'orientalkopikedaikopitiamorientalkopi':{'oriental kopi'}}
 values.update(variants.get(c,set()))
 if c=='famicafe':values.update(['familymart','family mart'])
 if c=='starbuckscoffee':values.add('starbucks')
 if c=='dunkindonuts':values.add('dunkin')
 if 'coffeebean' in c:values.update(['coffee bean','coffee bean tea leaf','coffee bean and tea leaf'])
 if c=='baskbearcoffee':values.add('bask bear')
 if c=='koithmalaysia':values.add('koi the')
 return values

def brand_in_text(alias,text):
 a,b=brand(alias),brand(text)
 if a in GENERIC:return False
 if (' '+a+' ') in (' '+b+' '):return True
 # Join only a complete word, never a substring (Andes != Yat Ka Yan Dessert).
 c=compact(a)
 return len(c)>=5 and c in b.split()

def qualified_brand(alias,title):
 a,b=brand(alias),brand(title)
 # Equivalent spelling of a full brand: '&' punctuation is already removed by
 # brand(), while a publisher may spell the same conjunction as 'and'.
 a=re.sub(r'\band\b',' ',a);b=re.sub(r'\band\b',' ',b)
 a=' '.join(a.removeprefix('the ').split());b=' '.join(b.removeprefix('the ').split())
 for prefix in ['menu ','harga ','latest ','new ']:
  if b.startswith(prefix):b=b[len(prefix):]
 variants=[a]
 c=compact(a)
 if c in b.split():variants.append(c)
 markers={'menu','menus','price','prices','malaysia','singapore','delivery','harga','latest','updated','2026','2027'}
 for value in variants:
  if b==value:return True
  if b.startswith(value+' '):return b[len(value)+1:].split()[0] in markers
 return False

def collect(args):
 root=pathlib.Path(args.workdir);root.mkdir(parents=True,exist_ok=True);fetch=Sources(root/'pages',min_delay=1)
 data=json.loads(pathlib.Path(args.live).read_text());groups={}
 for r in data['outlets']:
  currency='SGD' if r['city']=='Singapore' else 'MYR'
  for alias in brand_aliases(r):groups.setdefault((currency,compact(alias)),{'alias':alias,'names':set(),'keys':set(),'brands':set()});groups[currency,compact(alias)]['names'].add(r['name']);groups[currency,compact(alias)]['keys'].add(r['key']);groups[currency,compact(alias)]['brands'].update([r['brand']] if r.get('brand') and r['city']!='Singapore' else [])
 links={};errors=0
 queue=list(SEEDS);seen=set()
 while queue and len(seen)<40:
  currency,url=queue.pop(0)
  if url in seen:continue
  seen.add(url)
  try:body=fetch.get(url)
  except Exception:errors+=1;continue
  if body.lstrip().startswith(b'<?xml'):
   try:
    x=ET.fromstring(body)
    for node in x.iter():
     if node.tag in ('loc','{http://www.sitemaps.org/schemas/sitemap/0.9}loc') and node.text:
      link=node.text.strip()
      if link.endswith('.xml'):
       if 'post-sitemap' in link or 'menu' in link or 'sitemap-0' in link:queue.append((currency,link))
      else:links[currency,link]=None
   except ET.ParseError:pass
  else:
   s=BeautifulSoup(body,'html.parser')
   for a in s.select('a[href]'):
    link=urllib.parse.urljoin(url,a['href']);u=urllib.parse.urlparse(link)
    if u.netloc==urllib.parse.urlparse(url).netloc and 'menu' in u.path.lower() and not u.query:links[currency,link]=None
  if len(links)>12000:break
 # URLs are discovery hints only; H1 and the item markup must also match.
 proposals=[];done=set();candidates=[]
 for (currency,link) in links:
  slug=urllib.parse.urlparse(link).path.rstrip('/').rsplit('/',1)[-1]
  if re.search(r'\.(?:jpe?g|png|webp|gif|svg|avif|pdf|mp4|xml)$',slug,re.I):continue
  if re.search(r'best-|compare|comparison|secret-menu|breakfast-menu|kids-menu',slug):continue
  text=compact(slug)
  matched=[(alias,g) for (cc,alias),g in groups.items() if cc==currency and len(alias)>=3 and brand_in_text(g['alias'],slug)]
  if matched:
   alias,g=max(matched,key=lambda pair:len(pair[0]));candidates.append((len(g['keys']),currency,link,alias,g))
 for _,currency,link,alias,g in sorted(candidates,key=lambda v:-v[0]):
  if (currency,alias) in done or len(proposals)>=args.max_sources:continue
  try:
   body=fetch.get(link)
   if body.lstrip().startswith(b'%PDF'):continue
   s=BeautifulSoup(body,'html.parser')
  except Exception:errors+=1;continue
  h=s.select_one('h1');title=brand(h.get_text(' ',strip=True)) if h else ''
  if not qualified_brand(g['alias'],title):continue
  selector='table tbody tr';name='td:first-child';price='td:last-child';kind='Third-party menu guide'
  if len(s.select('.menu-item h3'))>=2:selector='.menu-item';name='h3';price='.text-amber-400';kind='Third-party menu listing'
  elif urllib.parse.urlparse(link).netloc=='menuprices.sg':selector='table tbody tr';name='td:first-child';price='td.p';kind='Third-party menu listing'
  else:
   tables=[t for t in s.select('table') if (t.select_one('thead th:first-child') or t.select_one('tr:first-child th:first-child')) and (t.select_one('thead th:first-child') or t.select_one('tr:first-child th:first-child')).get_text(' ',strip=True).lower() in HEADERS]
   if sum(len(t.select('tbody tr')) for t in tables)<2:continue
  if s.select_one('table tbody th[scope="row"]'):name='th[scope="row"], td:first-child'
  if urllib.parse.urlparse(link).netloc=='halalcrowd.sg':price='td:first-of-type'
  notes='Publisher-reported shared '+('Singapore' if currency=='SGD' else 'Malaysia')+' menu reference. Prices, sizes, order channels and outlet participation may differ; check the source and selected outlet before ordering.'
  row={'id':'guide-discovered-'+digest(link)[:16],'names':sorted(g['names']),'brands':sorted(g['brands']),'url':link,'currency':currency,'item_selector':selector,'name_selector':name,'price_selector':price,'require_price':True,'source_kind':kind,'partial':True,'price_note':notes}
  proposals.append(row);done.add((currency,alias));pathlib.Path(args.out).write_text(json.dumps(proposals,ensure_ascii=False,indent=2))
  print(json.dumps({'country':currency,'brand':g['alias'],'potential_outlets':len(g['keys']),'source':link,'sources_found':len(proposals)}),flush=True)
 print(json.dumps({'proposals':len(proposals),'unavailable_sources':errors,'discovered_links':len(links)}),flush=True)

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--live',required=True);ap.add_argument('--workdir',required=True);ap.add_argument('--out',required=True);ap.add_argument('--max-sources',type=int,default=100);args=ap.parse_args();collect(args)
if __name__=='__main__':main()
