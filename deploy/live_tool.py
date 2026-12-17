"""Run from the ERP-AGENT checkout with its own venv. Only part_search is exposed."""
import hashlib
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack

import httpx
from dotenv import dotenv_values


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def stop(process):
    process.terminate()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait()


def run():
    env = {"PATH":os.environ["PATH"], "NO_PROXY":"127.0.0.1", "PYTHONDONTWRITEBYTECODE":"1"}
    token = secrets.token_hex(32)
    model = "deepseek-flash"
    with ExitStack() as resources:
        def start(args, **extra):
            process = subprocess.Popen(args, env={**env, **extra}, stdout=subprocess.DEVNULL,
                                       stderr=subprocess.DEVNULL)
            resources.callback(stop, process)
            return process

        fixture = str(port())
        start([sys.executable, "-m", "deploy.mock_erp"], MOCK_ERP_HOST="127.0.0.1", MOCK_ERP_PORT=fixture)
        mcp_port = str(port())
        start([sys.executable, "-m", "src.mcp_server.server_main"], MCP_HOST="127.0.0.1",
              MCP_PORT=mcp_port, ERP_BASE_URL="http://127.0.0.1:"+fixture)
        address = "127.0.0.1:"+str(port())
        base = "http://"+address
        cfg = {"strategy":"prefix_hash", "firstms":90000, "flat":True,
               "tenants":[{"id":"probe","hash":hashlib.sha256(token.encode()).hexdigest(),
                           "models":[model],"allow":["part_search"],"inline":True,
                           "rpm":20,"tpm":100000,"sse":4,"budget":50000,"cost":100000}],
               "nodes":{"provider":{"url":"https://api.deepseek.com/v1","keyenv":"AG_UPSTREAM_DEEPSEEK"}},
               "routes":{model:[["provider"]]},
               "servers":{"erp":{"url":f"http://127.0.0.1:{mcp_port}/sse","sse":True}}}
        path = Path(resources.enter_context(tempfile.TemporaryDirectory())) / "gate.yaml"
        path.write_text(json.dumps(cfg))
        secret = dotenv_values(".env", interpolate=False)["DEEPSEEK_API_KEY"]
        start([sys.argv[1],"-listen",address,"-config",str(path)], AG_UPSTREAM_DEEPSEEK=secret)
        client = resources.enter_context(httpx.Client(base_url=base,trust_env=False,timeout=95,
                                        headers={"Authorization":"Bearer "+token}))
        def rpc(method,params):
            result = client.post("/mcp",json={"jsonrpc":"2.0","method":method,"params":params,"id":1})
            return result.raise_for_status().json()["result"]
        for _ in range(60):
            try:
                tools = rpc("tools/list",{})["tools"]
                break
            except (httpx.ConnectError, KeyError):
                time.sleep(.25)
        else:
            raise RuntimeError("fixture unavailable")
        assert [t["name"] for t in tools]==["part_search"]
        tool = {"type":"function","function":{"name":"part_search","parameters":tools[0]["inputSchema"],
                                              "description":"按零件名称查询模拟采购目录"}}
        messages = [{"role":"user","content":"使用工具搜索制动片，name 填制动片。根据工具返回只回答第一条记录的名称和采购价。"}]
        def chat(**kwargs):
            data = {"model":model,"messages":messages,"max_tokens":200,"thinking":{"type":"disabled"},**kwargs}
            response = client.post("/v1/chat/completions",json=data).raise_for_status()
            return response.json()["choices"][0]["message"]
        first = chat(tools=[tool],tool_choice="required")
        invocation, = first["tool_calls"]
        args = json.loads(invocation["function"]["arguments"])
        assert invocation["function"]["name"]=="part_search" and args=={"name":"制动片"}
        result = rpc("tools/call",{"name":"part_search","arguments":args})
        raw = result["content"][0]["text"]
        assert not result.get("isError") and "purchasePrice" in raw
        messages.extend([first,{"role":"tool","tool_call_id":invocation["id"],"content":raw}])
        answer = chat(tools=[tool],tool_choice="none")["content"]
        import re
        price = float(re.search(r'"purchasePrice"\s*:\s*([0-9.]+)',raw)[1])
        assert "制动片" in answer and price in [float(x) for x in re.findall(r"\d+(?:\.\d+)?",answer)]
        print("PASS: DeepSeek -> AgentGate -> ERP FastMCP -> mock ERP -> DeepSeek; name and price verified")


if __name__=="__main__":
    run()
