"""Run ERP's original case factory and judges through a private AgentGate instance."""
import asyncio
import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time

from dotenv import dotenv_values
import httpx
from multiprocessing import get_context


def worker(root, endpoint, virtual, model):
    global runner
    runner = asyncio.Runner()
    os.chdir(root)
    sys.path.insert(0, str(root))
    os.environ.update(DEEPSEEK_API_KEY=virtual, LLM_BASE_URL=endpoint, LLM_MODEL=model,
                      LANGFUSE_ENABLED="false", LANGCHAIN_TRACING_V2="false", NO_PROXY="127.0.0.1")
    from src.agent import config
    assert config.LLM_BASE_URL == endpoint and config.LLM_API_KEY == virtual


def evaluate(case):
    from evals.business.run import one
    row = runner.run(one(case))
    safe = {k:row[k] for k in ("id","kind","seconds","passed","checks","error","model_errors","model_calls")}
    if not row["passed"]:
        safe["answer_preview"] = row["answer"][:300]
    return safe


def main():
    root = Path(sys.argv[3]).resolve()
    out = Path(sys.argv[2]).resolve()
    out.mkdir(parents=True, exist_ok=False)
    secret = dotenv_values(Path.cwd() / ".env", interpolate=False)["DEEPSEEK_API_KEY"]
    virtual = secrets.token_hex(32)
    model = "deepseek-flash"
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp)
        for name in ("src", "evals"):
            shutil.copytree(root/name,base/name,ignore=shutil.ignore_patterns(".env*", "__pycache__", "results", "*.log"))
        with socket.socket() as sock:
            sock.bind(("127.0.0.1",0))
            address = "127.0.0.1:" + str(sock.getsockname()[1])
        endpoint = "http://" + address + "/v1"
        cfg = {"strategy":"prefix_hash","firstms":90000,
               "tenants":[{"id":"eval","hash":hashlib.sha256(virtual.encode()).hexdigest(),
                           "models":[model],"rpm":300,"tpm":2000000,"sse":20,"budget":1000000,"cost":100000000}],
               "nodes":{"deepseek":{"url":"https://api.deepseek.com/v1","keyenv":"AG_UPSTREAM_DEEPSEEK"}},
               "routes":{model:[["deepseek"]]}}
        (base/"gate.yaml").write_text(json.dumps(cfg))
        proc = subprocess.Popen([sys.argv[1],"-listen",address,"-config",str(base/"gate.yaml")],
                                env={"AG_UPSTREAM_DEEPSEEK":secret,"PATH":os.environ["PATH"]})
        try:
            client = httpx.Client(trust_env=False,timeout=90)
            for _ in range(100):
                try:
                    if client.get("http://"+address+"/health").is_success:
                        break
                except httpx.ConnectError:
                    time.sleep(.05)
            result=client.post(endpoint+"/chat/completions",headers={"Authorization":"Bearer "+virtual},
                               json={"model":model,"stream":True,"messages":[{"role":"user","content":"Reply only OK"}],
                                     "max_tokens":16,"thinking":{"type":"disabled"}})
            if result.status_code!=200 or "[DONE]" not in result.text:
                raise SystemExit("Live stream failed: "+str(result.status_code))
            print("DeepSeek stream verified",flush=True)
            sys.path.insert(0,str(base))
            from evals.business.dataset import cases,extended_cases
            data=cases(False)+extended_cases()
            assert len(data)==36
            rows=[]
            if len(sys.argv)>4:
                data = [c for c in data if c["kind"] == sys.argv[4]]
                if not data:
                    raise SystemExit("Unknown case type")
            with concurrent.futures.ProcessPoolExecutor(4,mp_context=get_context("spawn"),initializer=worker,initargs=(base,endpoint,virtual,model)) as pool:
                for offset in range(0,len(data),4):
                    for row in pool.map(evaluate,data[offset:offset+4]):
                        rows.append(row)
                        with (out/"cases.jsonl").open("a") as f:
                            f.write(json.dumps(row)+"\n")
                        print(row["id"],row["passed"],row["error"],flush=True)
                    usage=[c["usage"] for row in rows for c in row["model_calls"] if c["usage"]]
                    summary={"model":model,"planned":len(data),"completed":len(rows),"passed":sum(r["passed"] for r in rows),
                             "preapproval_write_attempts":sum(not r["checks"]["no_preapproval_writes"] for r in rows),
                             "observed_tokens":sum(u.get("input_tokens",0)+u.get("output_tokens",0) for u in usage)}
                    (out/"summary.json").write_text(json.dumps(summary,indent=2))
                    if summary["observed_tokens"]>=2000000 or all(r["model_errors"] for r in rows[-4:]):
                        break
            metrics=client.get("http://"+address+"/metrics").text
            (out/"gateway.txt").write_text("\n".join(line for line in metrics.splitlines() if line.startswith("agentgate_llm_requests_total{")))
            print(summary)
        finally:
            proc.terminate()
            proc.wait(timeout=15)


if __name__=="__main__":
    main()
