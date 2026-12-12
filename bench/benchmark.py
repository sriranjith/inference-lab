#!/usr/bin/env python3
"""Small streaming HTTP benchmark. Token throughput uses server-reported usage only."""
import argparse, concurrent.futures, json, platform, statistics, time, urllib.request, urllib.error
from pathlib import Path

p = argparse.ArgumentParser()
p.add_argument('--url', default='http://127.0.0.1:8080/v1/chat/completions')
p.add_argument('--model', default='Qwen/Qwen2.5-0.5B-Instruct-GGUF')
p.add_argument('--requests', type=int, default=10)
p.add_argument('--concurrency', type=int, default=1)
p.add_argument('--output', default='results/run.json')
a = p.parse_args()
if a.requests < 1 or a.concurrency < 1: p.error('requests and concurrency must be positive')
payload = json.dumps({'model':a.model,'messages':[{'role':'user','content':'Explain Kubernetes reconciliation in two sentences.'}],'max_tokens':64,'temperature':0,'stream':True,'stream_options':{'include_usage':True}}).encode()

def request():
    start=time.monotonic(); first=None; chunks=0; usage=None
    try:
        req=urllib.request.Request(a.url,data=payload,headers={'Content-Type':'application/json'})
        with urllib.request.urlopen(req,timeout=180) as response:
            for raw in response:
                line=raw.decode('utf-8').strip()
                if not line.startswith('data:'): continue
                data=line[5:].strip()
                if data=='[DONE]': continue
                item=json.loads(data)
                if item.get('usage'): usage=item['usage']
                choices=item.get('choices') or []
                if choices and choices[0].get('delta',{}).get('content'):
                    if first is None: first=time.monotonic()-start
                    chunks+=1
        if first is None: raise ValueError('no streamed content')
        return {'ok':True,'ttft_s':first,'latency_s':time.monotonic()-start,'chunks':chunks,'usage':usage}
    except Exception as exc:
        return {'ok':False,'latency_s':time.monotonic()-start,'error':str(exc)}

warmup=request()
if not warmup['ok']: raise SystemExit('Warmup failed: '+warmup['error'])
start=time.monotonic()
with concurrent.futures.ThreadPoolExecutor(max_workers=a.concurrency) as pool: results=list(pool.map(lambda _:request(),range(a.requests)))
elapsed=time.monotonic()-start; successes=[x for x in results if x['ok']]
def percentile(vals,q):
    vals=sorted(vals)
    return vals[min(len(vals)-1, max(0, __import__('math').ceil(q*len(vals))-1))] if vals else None
tokens=sum((x['usage'] or {}).get('completion_tokens',0) for x in successes)
report={'timestamp_utc':time.strftime('%Y-%m-%dT%H:%M:%SZ',time.gmtime()),'host':platform.platform(),'url':a.url,'model':a.model,'requests':a.requests,'concurrency':a.concurrency,'prompt':'Explain Kubernetes reconciliation in two sentences.','max_tokens':64,'temperature':0,'warmup_requests':1,'duration_s':elapsed,'successes':len(successes),'errors':len(results)-len(successes),'requests_per_s':len(successes)/elapsed,'output_tokens_per_s':tokens/elapsed if successes and all(x['usage'] is not None for x in successes) else None,'p50_ttft_s':percentile([x['ttft_s'] for x in successes],.5),'p95_ttft_s':percentile([x['ttft_s'] for x in successes],.95),'p95_latency_s':percentile([x['latency_s'] for x in successes],.95),'results':results}
path=Path(a.output);path.parent.mkdir(parents=True,exist_ok=True);path.write_text(json.dumps(report,indent=2)+'\n');print(json.dumps({k:v for k,v in report.items() if k!='results'},indent=2)); print('Saved:',path)
if not successes: raise SystemExit(1)
