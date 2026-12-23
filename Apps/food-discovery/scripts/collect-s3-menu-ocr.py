#!/usr/bin/env python3
"""One OCR run with private S3 evidence and a durable US$20 ceiling.

Supports AWS Textract and the already-configured Google Vision OCR service. Each request is reserved durably before
calling the service; uncertain/failed requests are never retried automatically.
Every original image and any converted OCR input is uploaded privately to S3.
"""
import argparse,atexit,base64,datetime as dt,hashlib,io,json,math,os,pathlib,re,secrets,statistics,subprocess,time,urllib.request
import boto3
from botocore.config import Config
from botocore.exceptions import ClientError
from PIL import Image,ImageOps
from public_sources import Sources,stamp,digest,public_url
RATE=0.0015
RESERVE=2.0
BUDGET=20.0
MAX_BYTES=2*1024*1024
MAX_STAGED_BYTES=2*1024*1024*1024
PRICE=re.compile(r'(?i)(?:SGD|S\$|MYR|RM|\$)\s*\d{1,4}(?:[.,]\d{1,2})?')
BAD=re.compile(r'(?i)\b(?:subtotal|total|cash|change|balance|payment|gst|delivery fee|minimum spend|voucher|discount|telephone|phone|opening hours|copyright|call us|terms|service charge|minimum order)\b')
FOOD=re.compile(r'(?i)\b(?:nasi|mee|mi|bihun|ayam|ikan|daging|sotong|udang|roti|prata|briyani|biryani|kambing|telur|sambal|sayur|soup|chicken|beef|lamb|prawn|rice|noodle|pasta|burger|pizza|cake|bread|bun|salad|fish|cheese|chocolate|tea|coffee|kopi|teh|juice|milk|latte|americano|curry|goreng|laksa|satay|rendang|sushi|don|wings|fries|tart|muffin|pancake|waffle|ice cream|yogurt|yoghurt|dessert|croissant|butter|garlic|tuna|salmon|maki|spaghetti|lasagna|mutton|seafood|soda|water|lemon|strawberry|mango|durian|matcha|mocha|cocoa|milo|espresso|cappuccino|coconut|cendol|kueh|kuih|set|combo|platter)\b')

def image_ceiling(budget,prior=0):
 if not math.isfinite(budget) or not 0<budget<=BUDGET or prior<0 or prior+RESERVE>=budget:raise ValueError('OCR budget must be at most US$20 including prior spending and reserve')
 return math.floor((budget-RESERVE-prior)/RATE)

def textract_items(response,currency):
 lines=[b for b in response.get('Blocks',[]) if b.get('BlockType')=='LINE' and b.get('Confidence',0)>=95]
 words=[b for b in response.get('Blocks',[]) if b.get('BlockType')=='WORD' and b.get('Confidence',0)>=95]
 samples=[]
 for line in lines:
  text=line.get('Text','');matches=list(PRICE.finditer(text))
  if matches:
   start=0
   for price in matches:
    name=text[start:price.start()].strip(' .:-|•');start=price.end();samples.append((name,price.group()))
 # Some boards put price and name in separate blocks at the same vertical level.
 for price_line in lines:
  text=price_line.get('Text','').strip()
  if not PRICE.fullmatch(text):continue
  box=price_line.get('Geometry',{}).get('BoundingBox',{});mid=box.get('Top',0)+box.get('Height',0)/2;left=box.get('Left',0)
  candidates=[]
  for line in lines:
   b=line.get('Geometry',{}).get('BoundingBox',{});name=line.get('Text','')
   if PRICE.search(name) or BAD.search(name):continue
   y=b.get('Top',0)+b.get('Height',0)/2
   if b.get('Left',1)<left and abs(y-mid)<=max(0.004,min(b.get('Height',0),box.get('Height',0))*0.45):candidates.append((b.get('Left',0),name))
  if candidates:samples.append((max(candidates,key=lambda v:v[0])[1],text))
 items=[];seen=set()
 for name,price in samples:
  name=re.sub(r'^\d+[.)]\s*','',name).strip()
  if not 3<=len(name)<=150 or BAD.search(name) or not FOOD.search(name):continue
  if currency=='MYR' and re.search(r'S\$|SGD',price,re.I):continue
  if currency=='SGD' and re.search(r'RM|MYR',price,re.I):continue
  key=re.sub(r'\s+',' ',name.lower())
  if key in seen:continue
  seen.add(key);items.append({'name':name,'price':price,'currency':currency})
 return items[:500] if len(items)>=2 else []

def vision_as_lines(result):
 blocks=[]
 for page in result.get('fullTextAnnotation',{}).get('pages',[]):
  width,height=page.get('width',1),page.get('height',1);words=[]
  for block in page.get('blocks',[]):
   for para in block.get('paragraphs',[]):
    for word in para.get('words',[]):
     vs=word.get('boundingBox',{}).get('vertices',[])
     if not vs:continue
     xs=[v.get('x',0)/width for v in vs];ys=[v.get('y',0)/height for v in vs]
     words.append((min(xs),(min(ys)+max(ys))/2,max(ys)-min(ys),''.join(s.get('text','') for s in word.get('symbols',[])),word.get('confidence',0)))
  median=statistics.median(w[2] for w in words) if words else 0;rows=[]
  for word in sorted(words,key=lambda w:w[1]):
   if rows and abs(word[1]-rows[-1][0])<=max(.002,median*.35):rows[-1][1].append(word)
   else:rows.append((word[1],[word]))
  for y,row in rows:
   # Retain the measured confidence; low-confidence rows will not be published.
   blocks.append({'BlockType':'LINE','Confidence':100*min(w[4] for w in row),'Text':' '.join(w[3] for w in sorted(row)),'Geometry':{'BoundingBox':{'Top':y-median/2,'Left':min(w[0] for w in row),'Height':median}}})
 return {'Blocks':blocks,'provider':'vision'}

class Run:
 def __init__(self,config,workdir):
  self.config=config;self.root=pathlib.Path(workdir);self.root.mkdir(exist_ok=True,parents=True);self.root.chmod(0o700)
  self.provider=config.get('provider','textract');self.bucket=config['bucket'];self.prefix=config.get('prefix','ocr-expansion');self.s3=boto3.client('s3',region_name=config['region']);self.ocr=boto3.client('textract',region_name=config['region'],config=Config(retries={'total_max_attempts':1},connect_timeout=10,read_timeout=60))
  controls=self.s3.get_public_access_block(Bucket=self.bucket)['PublicAccessBlockConfiguration']
  if not all(controls.values()):raise ValueError('S3 public access must be fully blocked')
  self.s3.get_bucket_encryption(Bucket=self.bucket)
  if config['region']!='ap-southeast-1':raise ValueError('Verify regional Textract pricing before using another region')
  verified=dt.datetime.fromisoformat(config.get('rate_verified_at',''))
  if (dt.datetime.now(dt.timezone.utc)-verified).total_seconds()>86400:raise ValueError('Refresh the official OCR price verification before another day’s run')
  self.lock_key=self.prefix+'/run.lock';self.lock_etag=None
  try:
   reply=self.s3.put_object(Bucket=self.bucket,Key=self.lock_key,Body=json.dumps({'owner':secrets.token_hex(16),'started':stamp()}).encode(),ContentType='application/json',ServerSideEncryption='AES256',IfNoneMatch='*');self.lock_etag=reply['ETag']
  except ClientError:raise ValueError('An OCR run lock already exists or cannot be acquired; no OCR request was sent')
  atexit.register(self.close)
  self.limit=image_ceiling(config.get('ocr_budget_usd',20),config.get('prior_ocr_usd',0));self.state_path=self.root/'run.json'
  try:self.state=json.loads(self.s3.get_object(Bucket=self.bucket,Key=self.prefix+'/run.json')['Body'].read())
  except self.s3.exceptions.NoSuchKey:
   if self.state_path.exists():self.state=json.loads(self.state_path.read_text())
   elif (dt.datetime.now(dt.timezone.utc)-dt.datetime.fromisoformat(config['started'])).total_seconds()>86400:raise ValueError('An older run needs its prior spending ledger; budget cannot reset')
   else:self.state={'started':stamp(),'attempts':0,'staged_bytes':0,'budget_usd':config.get('ocr_budget_usd',20),'prior_ocr_usd':config.get('prior_ocr_usd',0),'rate_usd':RATE,'reserve_usd':RESERVE,'bucket':self.bucket,'photos':{}}
  if self.state['budget_usd']!=config.get('ocr_budget_usd',20) or self.state['prior_ocr_usd']!=config.get('prior_ocr_usd',0) or self.state['bucket']!=self.bucket:raise ValueError('Resume budget/storage mismatch')
  self.fetch=Sources(self.root/'source-cache',min_delay=0.5)
  if self.provider=='vision':
   self.project=os.environ.get('GOOGLE_CLOUD_PROJECT')
   if not self.project:raise ValueError('Configure the existing OCR project outside Git')
   self.token=subprocess.check_output(['gcloud','auth','print-access-token'],text=True).strip()
 def vision(self,data):
  payload={'requests':[{'image':{'content':base64.b64encode(data).decode()},'features':[{'type':'DOCUMENT_TEXT_DETECTION'}]}]}
  request=urllib.request.Request('https://vision.googleapis.com/v1/images:annotate',data=json.dumps(payload).encode(),headers={'Authorization':'Bearer '+self.token,'X-Goog-User-Project':self.project,'Content-Type':'application/json'})
  with urllib.request.urlopen(request,timeout=90) as response:result=json.load(response)
  result=result['responses'][0]
  if result.get('error'):raise RuntimeError('OCR service returned an error; paid request remains reserved')
  converted=vision_as_lines(result);converted['raw_vision']=result;return converted
 def close(self):
  if self.lock_etag:
   try:self.s3.delete_object(Bucket=self.bucket,Key=self.lock_key,IfMatch=self.lock_etag)
   except Exception:pass
   self.lock_etag=None
 def put(self,key,data,content_type='application/json'):
  self.s3.put_object(Bucket=self.bucket,Key=self.prefix+'/'+key,Body=data,ContentType=content_type,ServerSideEncryption='AES256')
 def checkpoint(self):
  self.state['updated']=stamp();self.state['ocr_estimate_usd']=round(self.state['attempts']*RATE,6);data=json.dumps(self.state).encode();self.state_path.write_bytes(data);self.put('run.json',data)
 def process(self,candidate):
  photo=candidate['photo'];provider=getattr(self,'provider','textract');key=digest(photo) if provider=='textract' else digest(provider+'|'+photo)
  if key in self.state['photos'] or self.state['attempts']>=self.limit:return None
  public_url(photo);entry={'status':'downloading','photo':photo,'source':candidate['source'],'provider':provider};self.state['photos'][key]=entry
  try:
   raw=self.fetch.get(photo)
   if len(raw)>MAX_BYTES:entry['status']='skipped_size';self.checkpoint();return None
   with Image.open(io.BytesIO(raw)) as image:
    if image.width*image.height>20_000_000:raise ValueError('Image dimensions exceed limit')
    image=ImageOps.exif_transpose(image).convert('RGB');image.thumbnail((4000,4000));out=io.BytesIO();image.save(out,'JPEG',quality=92);data=out.getvalue()
   if self.state['staged_bytes']+len(raw)+len(data)>MAX_STAGED_BYTES:entry['status']='skipped_storage_ceiling';self.checkpoint();return None
   image_hash=hashlib.sha256(data).hexdigest()
   # Byte-equivalent source URLs reuse the paid result without another OCR call.
   duplicates=next((v for v in self.state['photos'].values() if v.get('image_hash')==image_hash and v.get('provider','textract')==provider and v.get('status')=='complete'),None)
   self.put('originals/'+key,raw,'application/octet-stream');self.put('images/'+image_hash+'.jpg',data,'image/jpeg');self.state['staged_bytes']+=len(raw)+len(data)
   entry['image_hash']=image_hash
   if duplicates:
    response=json.loads(self.s3.get_object(Bucket=self.bucket,Key=self.prefix+'/ocr/'+provider+'/'+image_hash+'.json')['Body'].read());entry['status']='complete';entry['reused']=True
   else:
    # Persist the reservation before the billable call. A timeout remains charged
    # in the ledger and is intentionally not retried by this script or the SDK.
    entry['status']='reserved';self.state['attempts']+=1;self.checkpoint()
    response=self.vision(data) if provider=='vision' else self.ocr.detect_document_text(Document={'S3Object':{'Bucket':self.bucket,'Name':self.prefix+'/images/'+image_hash+'.jpg'}})
    self.put('ocr/'+provider+'/'+image_hash+'.json',json.dumps(response).encode());entry['status']='complete'
   items=textract_items(response,candidate.get('currency','SGD'))
   row=None
   if items:
    for i in items:i['url']=candidate['source']
    row={'id':'s3-ocr-'+key,'names':list(dict.fromkeys(o['name'] for o in candidate['outlets'])),'outlet_keys':list(dict.fromkeys(o['key'] for o in candidate['outlets'])),'url':candidate['source'],'photo_url':photo,'currency':candidate.get('currency','SGD'),'items':items,'fetched':stamp(),'checked':stamp(),'source_kind':'Machine-transcribed public menu photo','partial':True,'price_note':'Partial high-confidence OCR transcription; check the original photo for options, taxes and current availability.','ocr_run':self.prefix}
    self.put('candidates/'+key+'.json',json.dumps(row,ensure_ascii=False).encode());(self.root/(key+'.json')).write_text(json.dumps(row,ensure_ascii=False));entry['menu_items']=len(items)
   self.checkpoint();return row
  except Exception as error:
   entry['status']='failed_after_reservation' if entry.get('status')=='reserved' else 'unavailable';entry['error_type']=type(error).__name__;self.checkpoint()
   if isinstance(error,ClientError) and error.response.get('Error',{}).get('Code') in ('AccessDeniedException','AccessDenied','InvalidS3ObjectException','SubscriptionRequiredException'):raise RuntimeError('OCR service/storage access failed; collection stopped without further paid requests') from None
   return None

def main():
 ap=argparse.ArgumentParser(description=__doc__);ap.add_argument('--config',type=pathlib.Path,required=True);ap.add_argument('--manifest',type=pathlib.Path,required=True);ap.add_argument('--workdir',type=pathlib.Path,required=True);ap.add_argument('--max-new',type=int,default=200);ap.add_argument('--provider',choices=['textract','vision'],default='textract');args=ap.parse_args()
 config=json.loads(args.config.read_text());config['provider']=args.provider;run=Run(config,args.workdir);candidates=json.loads(args.manifest.read_text());run.put('inputs/manifest-'+stamp().replace(':','-')+'.json',json.dumps(candidates).encode());before=run.state['attempts'];menus=[]
 for c in sorted(candidates,key=lambda c:c.get('priority',0)):
  if run.state['attempts']-before>=args.max_new:break
  row=run.process(c)
  if row:menus.append(row)
  if run.state['attempts'] and run.state['attempts']%20==0:print(json.dumps({'ocr_attempts':run.state['attempts'],'ocr_estimate_usd':run.state['attempts']*RATE,'menus_this_batch':len(menus)}),flush=True)
 print(json.dumps({'attempts':run.state['attempts'],'ocr_estimate_usd':run.state['attempts']*RATE,'prior_ocr_usd':run.state['prior_ocr_usd'],'reserve_usd':RESERVE,'hard_ceiling_usd':run.state['budget_usd'],'new_menus':len(menus),'staged_bytes':run.state['staged_bytes']}),flush=True)
if __name__=='__main__':main()
