"""Offline smoke test using the ERP project's actual MCP loader and fixture image."""
import asyncio
import json
import os
import uuid
from openai import OpenAI
from src.agent.tools.mcp_client import load_mcp_tools
from scripts.smoke_procurement import list_orders, search_part

BASE = "http://fixture:8081"


async def main():
    client = OpenAI(api_key=os.environ["LLM_API_KEY"], base_url=os.environ["LLM_BASE_URL"])
    messages = [{"role": "user", "content": "查询制动片"}]
    result = client.chat.completions.create(model="chat", messages=messages)
    assert result.choices[0].message.content == "采购查询完成"
    stream = client.chat.completions.create(model="chat", messages=messages, stream=True)
    assert "".join(c.choices[0].delta.content or "" for c in stream if c.choices) == "采购查询完成"
    tools = {tool.name: tool for tool in await load_mcp_tools(force_refresh=True)}
    print("Discovered", len(tools), "ERP tools")
    part = search_part(BASE)
    response = await tools["part_search"].ainvoke({"name": "制动片"})
    assert part["name"] in str(response), str(response)[:300]
    count = len(list_orders(BASE))
    price = part["purchasePrice"]
    order = {"orderNumber": "AG-" + uuid.uuid4().hex[:10], "totalAmount": price * 2,
             "status": 0, "orderDetail": [{"partId": part["id"], "quantity": 2, "unitPrice": price}]}
    for decision in ["reject", "approve"]:
        if decision == "approve":
            await tools["order_create"].ainvoke({"order_data": json.dumps(order)})
        orders = list_orders(BASE)
        assert len(orders) == count + int(decision == "approve"), orders
    assert any(o["orderNumber"] == order["orderNumber"] for o in orders)
    print("OK: OpenAI stream and JSON, ERP query, scripted reject/approve")


asyncio.run(main())
