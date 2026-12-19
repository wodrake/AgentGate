'use strict';
const loadIAM = (() => {
 const root = document.querySelector('#tab-identity'), modal = document.querySelector('#iam-modal');
 const sections = {users:'用户', roles:'角色权限', credentials:'个人凭证', audit:'管理记录'};
 const actions = {create:'新建用户', edit:'编辑用户', role:'保存角色', status:'更改状态', issue:'签发凭证', rotate:'轮换凭证', revoke:'吊销凭证'};
 let data, page='users', filter='';
 const button=(label,action,id='',cls='ghost sm')=>`<button type="button" class="${cls}" data-action="${action}" data-id="${esc(id)}">${esc(label)}</button>`;
 const time=x=>new Date(x).toLocaleString('zh-CN',{hour12:false});
 const active=c=>!c.revoked && Date.parse(c.expires)>Date.now();
 const tag=(s,on=true)=>`<span class="iam-tag ${on?'':'off'}">${esc(s)}</span>`;
 const tools={part_search:'零件搜索',part_query:'零件详情',part_page:'零件列表',part_by_supplier:'供应商零件',supplier_get:'供应商详情',supplier_page:'供应商列表',supplier_query:'供应商查询',inventory_get:'库存详情',inventory_warning:'库存预警',inventory_check:'库存核对',inventory_page:'库存列表',order_page:'订单列表',order_get:'订单详情',order_statistics:'订单统计',order_search_details:'订单明细',order_create:'创建订单',order_update:'更新订单',inventory_outbound:'出库',inventory_inbound:'入库'};
 async function call(body) {
  const r=await fetch('/admin/identity',{method:body?'POST':'GET',cache:'no-store',headers:{Authorization:'Bearer '+creds.admin,'Content-Type':'application/json'},body:body?JSON.stringify(body):undefined});
  if(!r.ok) throw Error(r.status===401?'请在右上角「凭据」中填写管理令牌。':r.status===503?'身份服务不可用，请检查 PostgreSQL。':'保存失败，请检查 ID 是否重复、角色和工具权限是否有效。');
  return r.json();
 }
 function render(){
  const count=data.credentials.filter(active).length;
  root.innerHTML=`<div class="iam-head"><div><small>ACCESS CONTROL</small><h1>身份与权限</h1><p>管理采购助手的登录凭证和工具访问范围。保存后，下一次请求使用新权限。</p></div>
   <div>${button('刷新','refresh')} ${button('＋ 新建用户','create','','btn')}</div></div>
   <div class="iam-stats">${[['在用用户',data.users.filter(u=>u.enabled).length],['角色',data.roles.length],['有效凭证',count],['今日 Token',fmt(data.users.reduce((n,u)=>n+u.tokens,0))]].map(([label,value])=>`<div>${label}<b>${value}</b></div>`).join('')}</div>
   <div class="iam-tabs">${Object.entries(sections).map(([k,v])=>button(v,'tab',k,k===page?'sel':'')).join('')}</div>
   <div class="iam-box"><div class="iam-row"><input aria-label="筛选" id="iam-search" placeholder="按 ID、名称或角色筛选" value="${esc(filter)}">
    ${page==='roles'?button('＋ 新建角色','role','','btn'):page==='credentials'?button('＋ 签发凭证','issue','','btn'):page==='audit'?'最近 100 次变更':'按北京时间统计'}</div>
    <div id="iam-results"></div></div>`;
  root.querySelector('input').oninput=e=>{filter=e.target.value;rows()};
  rows();
 }
 function rows(){
  const results=root.querySelector('#iam-results');
  const table=(heads,items)=>`<table class="tbl"><thead><tr>${heads.map(x=>'<th>'+x+'</th>').join('')}</tr></thead><tbody>${items.map(cells=>'<tr>'+cells.map(x=>'<td>'+x+'</td>').join('')+'</tr>').join('')}</tbody></table>`;
  const list=data[page].filter(u=>JSON.stringify(u).toLowerCase().includes(filter.toLowerCase()));
  let html='';
  if(page==='users') html=table(['用户 / ID','角色','状态','今日 Token','操作'],list.map(u=>[
    `<div class="iam-person"><i>${esc(u.name[0])}</i><div>${esc(u.name)}<small>${esc(u.id)}</small></div></div>`,esc(u.role),tag(u.enabled?'已启用':'已停用',u.enabled),fmt(u.tokens),
    button('编辑','edit',u.id)+(u.enabled?button('签发','issue',u.id)+button('轮换','rotate',u.id):'')+button(u.enabled?'停用':'启用','status',u.id)]));
  if(page==='roles') html=table(['角色 ID','关联租户','已授权工具','操作'],list.map(r=>[esc(r.id),esc(r.tenant),`<div class="iam-tags">${r.tools.map(t=>tag(tools[t]||t)).join('')||'无'}</div>`,button('编辑权限','role',r.id)]));
  if(page==='credentials')html=table(['凭证编号','用户 ID','签发时间','到期时间','状态','操作'],list.map(c=>[esc(c.id.slice(0,8)),esc(c.user_id),time(c.created),time(c.expires),tag(c.revoked?'已吊销':active(c)?'有效':'已过期',active(c)),active(c)?button('吊销','revoke',c.id):'—']));
  if(page==='audit')html=table(['时间','操作者','操作','对象','变更明细'],list.map(a=>[time(a.at),esc(a.actor),esc(actions[a.action]),esc(a.target),esc(JSON.stringify(a.detail))]));
  results.innerHTML=list.length?html:'<div class="empty">暂无记录</div>';
 }
 function dialog(title,body,submit,fn){
  modal.innerHTML=`<form><div class="iam-row"><h3>${esc(title)}</h3>${button('×','close')}</div>${body}<p role="alert"></p><button class="btn">${submit}</button></form>`;
  modal.querySelector('[data-action=close]').onclick=()=>modal.close();
  modal.querySelector('form').onsubmit=async e=>{
   e.preventDefault();const f=e.currentTarget; const b=f.querySelector('.btn');b.disabled=true;
   try{await fn(new FormData(f))}catch(err){f.querySelector('[role=alert]').textContent=err.message}finally{b.disabled=false}
  };
  if(!modal.open)modal.showModal();
 }
 modal.onclose=()=>{modal.innerHTML=''};
 const opts=(items,value)=>items.map(k=>`<option ${k===value?'selected':''}>${esc(k)}</option>`).join('');
 const field=(title,name,v='',attrs='')=>`<label>${title}<input required name="${name}" value="${esc(v)}" ${attrs}></label>`;
 function edit(action,id){
  const u=data.users.find(x=>x.id===id),r=data.roles.find(x=>x.id===id);
  const idField=field('ID · 字母、数字、下划线或短横线','id',id,'pattern="[a-zA-Z0-9_\\-]{1,64}" '+(id?'readonly':''));
  let body='',submit='确认保存';
  if(action==='create'||action==='edit'){
   if(!data.roles.length){toast('请先创建一个角色',true);page='roles';render();return}
   body=idField+field('显示名称','name',u?.name,'maxlength="40"')+`<label>角色<select name="role">${opts(data.roles.map(x=>x.id),u?.role)}</select></label><p>保存后可在用户列表中签发个人凭证。</p>`;
  }else if(action==='role'){
   if(data.offline)return toast('MCP 目录不可用，请检查连接并刷新。',true);
   body=idField+`<label>关联租户<select name="tenant">${opts(Object.keys(data.catalog),r?.tenant)}</select></label><p>可勾选此租户允许的工具。取消勾选后，下一次调用即被拦截。</p><div class="iam-grid"></div>`;
  }else if(action==='issue'||action==='rotate'){
   body=`<label>用户 ID<select required name="id">${opts(data.users.filter(u=>u.enabled).map(u=>u.id),id)}</select></label>`+field('有效天数 · 1 至 365','days',30,'type="number" min="1" max="365"')+`<p>${action==='rotate'?'轮换会吊销该用户所有旧凭证及关联登录。':'新增一枚凭证，已有凭证仍然有效。'}凭证明文只显示一次。</p>`;
   submit=actions[action];
  }else if(action==='status') body=`<p>确认${u.enabled?'停用':'启用'}用户 ${esc(id)}？停用会立即使现有会话失效。</p>`;
  else if(action==='revoke'){body=`<p>确认吊销凭证 ${esc(id.slice(0,8))}？相关登录会话也会失效，此操作无法撤销。</p>`;submit='确认吊销'}
  else return;
  dialog(actions[action],body,submit,async f=>{
   const payload={action,id,...Object.fromEntries(f)};
   if(action==='status')payload.enabled=!u.enabled;
   if(action==='role'){payload.tools=f.getAll('tool');delete payload.tool}
   if(payload.days)payload.days=Number(payload.days);
   const result=await call(payload);
   if(result.secret){
    dialog('请保存个人凭证',`<p>用户 ${esc(payload.id)} · 关闭后无法再次查看</p><textarea readonly rows="3">${esc(result.secret)}</textarea><p>请通过安全渠道交给用户。</p>`,'复制凭证',async()=>{await navigator.clipboard.writeText(result.secret);toast('已复制')});
   }else{modal.close();toast('已保存')}
   filter='';await load();
  });
  if(action==='role'){
   const select=modal.querySelector('select');
   const draw=()=>{modal.querySelector('.iam-grid').innerHTML=data.catalog[select.value].map(t=>`<label><input type="checkbox" name="tool" value="${esc(t)}" ${r?.tenant===select.value&&r.tools.includes(t)?'checked':''}><span>${esc(tools[t]||t)}<small>${esc(t)}</small></span></label>`).join('')||'当前租户没有可用工具'};
   select.onchange=draw;draw();
  }
 }
 root.onclick=e=>{
  const b=e.target.closest('button');if(!b)return;
  const {action,id}=b.dataset;
  if(action==='tab'){page=id;filter='';render()}else if(action==='refresh')load();
  else if(action==='keys')document.getElementById('openKeys').click();
  else edit(action,id);
 };
 async function load(){
  try{
   data=await call();
   for(const k in sections)data[k]??=[];
   render();
  }catch(e){root.innerHTML=`<div class="iam-head"><h1>身份与权限</h1></div><div class="iam-box empty">${esc(e.message)} ${button('设置凭据','keys')} ${button('重试','refresh')}</div>`;}
 }
 return load;
})();
