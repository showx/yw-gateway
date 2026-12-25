<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElOption, ElPagination, ElSelect, ElSwitch } from 'element-plus'
import { Copy, ExternalLink, FolderPlus, Search, ShieldPlus, UserRoundPlus, Users } from 'lucide-vue-next'
import { api, ask, copy, reload, when, type Channel, type Route } from './api'
import EmployeeImport from './EmployeeImport.vue'
import { leadersByTeam, memberChoices, roleNames, rolePermissions, teamAccess, teamAccounts, toggleMembers, validUsername,
  type Leader, type Team, type TeamDirectory, type TeamRole } from './teamAdmin'

type Receipt = {username:string;password:string}
const directory = ref<TeamDirectory>()
const importTeam = ref(0)
const upstreams = ref<Channel[]>([])
const allModels = ref<Route[]>([])
const accounts = computed(()=>teamAccounts(upstreams.value,allModels.value))
const loading = ref(false)
const failed = ref(false)
const saving = ref(false)
const receipt = ref<Receipt & {enabled:boolean; role:TeamRole}>()
let generation = 0
let disposed = false
async function load() {
  const id = ++generation
  loading.value = true
  try {
    const [d,channels,routes] = await Promise.all([api<TeamDirectory>('/teams'),api<Channel[]>('/channels'),api<Route[]>('/models')])
    if (id!==generation) return
    upstreams.value = channels ?? []
    allModels.value = routes ?? []
    directory.value = {
      ...d, employees:d.employees ?? [],
      teams:(d.teams ?? []).map(t=>({...t,member_ids:t.member_ids ?? [],channel_ids:t.channel_ids ?? [],models:t.models ?? []})),
      leaders:(d.leaders ?? []).map(l=>({...l,role:l.role ?? 'leader',team_ids:l.team_ids ?? []})),
    }
    failed.value = false
  } catch { if (id===generation) failed.value = true }
  finally { if (id===generation) loading.value = false }
}
watch(reload,load,{immediate:true})
onBeforeUnmount(()=>{ disposed=true; generation++; receipt.value=undefined })
const busy = computed(()=>loading.value || saving.value || failed.value)
const portal = computed(()=>directory.value?.portal_url || directory.value?.portal_local_url || '')
const httpLAN = computed(()=>directory.value?.portal_url?.startsWith('http://'))
const teams = computed(()=>directory.value?.teams ?? [])
const employees = computed(()=>directory.value?.employees ?? [])
const leaders = computed(()=>directory.value?.leaders ?? [])
const teamByID = computed(()=>new Map(teams.value.map(t=>[t.id,t])))
const employeeByID = computed(()=>new Map(employees.value.map(e=>[e.id,e])))
const ungrouped = computed(()=>employees.value.filter(e=>!e.team_id).length)
const teamLeaders = computed(()=>leadersByTeam(leaders.value))
const view = ref<'teams'|'leaders'>('teams')
const groups = computed(()=>view.value==='teams')
const search = ref('')
const filter = ref('')
const page = ref(1)
const size = 15
function switchView(next:typeof view.value) {
  view.value=next
  search.value=filter.value=''
  page.value=1
}
const term = computed(()=>search.value.trim().toLowerCase())
const teamRows = computed(()=>teams.value.map(t=>{
  const owners=teamLeaders.value.get(t.id) ?? []
  const members=t.member_ids.map(id=>employeeByID.value.get(id)?.name || '#'+id)
  const names=t.channel_ids.map(id=>accounts.value.get(id)?.name || '失效渠道 #'+id)
  const access=teamAccess(accounts.value,t.channel_ids,t.models)
  return {t,owners,members,names,access}
}).filter(({t,owners,members,names})=>{
  if (filter.value==='empty' && members.length || filter.value==='unassigned' && owners.some(l=>l.enabled)) return false
  return !term.value || [t.name,t.description,...members,...names,...t.models,...owners.flatMap(l=>[l.name,l.username])].join(' ').toLowerCase().includes(term.value)
}))
const leaderRows = computed(()=>leaders.value.map(l=>({
  l, names:l.role==='admin' ? ['全部分组'] : l.team_ids.map(id=>teamByID.value.get(id)?.name || '#'+id),
})).filter(({l,names})=>{
  if ((filter.value==='admin' || filter.value==='leader') && filter.value!==l.role) return false
  if (filter.value==='on' && !l.enabled || filter.value==='off' && l.enabled || filter.value==='change' && !l.must_change) return false
  return !term.value || [l.name,l.username,roleNames[l.role],...names].join(' ').toLowerCase().includes(term.value)
}))
const count = computed(()=>groups.value ? teamRows.value.length : leaderRows.value.length)
const offset = computed(()=>(page.value-1)*size)
watch([filter,search],()=>page.value=1)
watch(count,n=>page.value=Math.min(page.value,Math.max(1,Math.ceil(n/size))))

async function commit(run:()=>Promise<void>) {
  if (disposed || busy.value) return
  saving.value=true
  try { await run() }
  catch { /* api displays the server error. Refresh versions after a conflict. */ }
  finally {
    if (!disposed) await load()
    saving.value=false
  }
}

const teamOpen = ref(false)
const team = ref({id:0,name:'',description:'',version:0})
const selected = ref(new Set<number>())
const channelIDs = ref<number[]>([])
const models = ref<string[]>([])
const limited = ref(false)
const access = computed(()=>teamAccess(accounts.value,channelIDs.value,models.value,limited.value))
function removeMissingAccounts() {
  channelIDs.value=channelIDs.value.filter(id=>accounts.value.has(id))
}
function removeMissingModels() {
  models.value=models.value.filter(name=>access.value.aliases.has(name))
}
const memberSearch = ref('')
const scope = ref('')
const choices = computed(()=>memberChoices(employees.value,team.value.id))
const inheriting = computed(()=>choices.value.filter(e=>e.can_inherit && !e.locked && selected.value.has(e.id)).length)
const visible = computed(()=>{
  const keyword=memberSearch.value.trim().toLowerCase()
  return choices.value.filter(e=>{
    if (scope.value==='selected' && !selected.value.has(e.id)) return false
    if (scope.value==='available' && (e.locked || selected.value.has(e.id))) return false
    if (scope.value==='locked' && !e.locked) return false
    return !keyword || [e.name,teamByID.value.get(e.team_id)?.name || '未分组','#'+e.id].join(' ').toLowerCase().includes(keyword)
  })
})
const eligible = computed(()=>visible.value.filter(e=>!e.locked))
const allSelected = computed(()=>eligible.value.length>0 && eligible.value.every(e=>selected.value.has(e.id)))
const removed = computed(()=>choices.value.filter(e=>e.assigned && !selected.value.has(e.id)).length)
const staleTeam = computed(()=>team.value.id!==0 && teamByID.value.get(team.value.id)?.version!==team.value.version)
function editTeam(t?:Team) {
  team.value=t ? {id:t.id,name:t.name,description:t.description,version:t.version} : {id:0,name:'',description:'',version:0}
  selected.value=new Set(t?.member_ids)
  channelIDs.value=[...(t?.channel_ids ?? [])]
  models.value=[...(t?.models ?? [])]
  limited.value=models.value.length>0
  memberSearch.value=scope.value=''
  teamOpen.value=true
}
async function saveTeam() {
  const {id,version,name,description}=team.value
  if (!name.trim()) return ElMessage.warning('请填写分组名称')
  if (staleTeam.value || busy.value || !access.value.valid) return
  if (choices.value.some(e=>e.locked && selected.value.has(e.id))) return ElMessage.warning('成员归属已变化，请重新打开分组')
  if (removed.value && !await ask('移出 '+removed.value+' 名成员？','移出后，这些员工将失去本组分配的 ChatGPT 权限，原组长也无法再查看他们的调用记录。再次加入时只能查看重新入组后的用量。','确认移出')) return
  await commit(async()=>{
    await api(id?'/teams/'+id:'/teams',id?'PUT':'POST',{
      name:name.trim(),description:description.trim(),member_ids:[...selected.value],...(id?{version}:{}),
      channel_ids:channelIDs.value,models:access.value.models,
    })
    if (disposed) return
    teamOpen.value=false
    if (!id) switchView('teams')
    ElMessage.success(id?'分组已更新':'分组已创建')
  })
}
async function removeTeam(t:Team) {
  if (t.member_ids.length || teamLeaders.value.has(t.id)) return
  if (!await ask('删除「'+t.name+'」？','该分组没有成员或关联组长，删除后无法恢复。','删除分组')) return
  await commit(async()=>{
    await api('/teams/'+t.id,'DELETE',{version:t.version})
    if (!disposed) ElMessage.success('分组已删除')
  })
}

const leaderOpen = ref(false)
const blankLeader = (role:TeamRole='leader')=>({id:0,version:0,name:'',username:'',enabled:true,...rolePermissions(role)})
const leader = ref(blankLeader())
const teamSearch = ref('')
const matchingTeams = computed(()=>teams.value.filter(t=>t.name.toLowerCase().includes(teamSearch.value.trim().toLowerCase())))
const currentLeader = computed(()=>leaders.value.find(l=>l.id===leader.value.id))
const staleLeader = computed(()=>leader.value.id!==0 && currentLeader.value?.version!==leader.value.version)
function editLeader(l?:Leader, role:TeamRole='leader') {
  leader.value=l ? {id:l.id,version:l.version,username:l.username,name:l.name,enabled:l.enabled,
    ...rolePermissions(l.role,l)} : blankLeader(role)
  teamSearch.value=''
  leaderOpen.value=true
}
function changeRole(role:TeamRole) {
  Object.assign(leader.value,rolePermissions(role,leader.value))
  teamSearch.value=''
}
async function saveLeader() {
  const {id,version,name,username,enabled,role}=leader.value
  const fields={name:name.trim(),username:username.trim(),enabled,...rolePermissions(role,leader.value)}
  if (busy.value || staleLeader.value) return
  if (!fields.name) return ElMessage.warning('请填写姓名')
  if (!validUsername(fields.username)) return ElMessage.warning('请按账号规则填写，不能使用 admin')
  if (role==='leader' && fields.enabled && !fields.team_ids.length) return ElMessage.warning('已启用的组长账号须至少选择一个分组')
  if (fields.team_ids.some(n=>!teamByID.value.has(n))) return ElMessage.warning('分组已变化，请重新打开组长账号')
  if (currentLeader.value?.enabled && !fields.enabled &&
    !await ask('停用「'+fields.username+'」？','当前登录会话将失效，该账号无法再登录查看分组数据。','确认停用')) return
  await commit(async()=>{
    if (id) {
      await api('/leaders/'+id,'PUT',{...fields,version})
      if (!disposed) ElMessage.success(roleNames[role]+'账号已更新')
    } else {
      const data=await api<Receipt>('/leaders','POST',fields)
      if (!disposed) { receipt.value={...data,enabled,role}; switchView('leaders') }
    }
    leaderOpen.value=false
  })
}
async function resetPassword(l:Leader) {
  if (!await ask('重置「'+l.username+'」的密码？','旧密码及登录会话将立即失效。新临时密码仅显示一次，24 小时内有效。','重置密码')) return
  await commit(async()=>{
    const data=await api<Receipt>('/leaders/'+l.id+'/reset-password','POST',{version:l.version})
    if (!disposed) receipt.value={...data,enabled:l.enabled,role:l.role}
  })
}
</script>

<template>
  <div class="page-head">
    <div><h1>分组与权限</h1><p>组长查看指定分组，管理员查看全部分组。只有超管能管理权限和查看对话正文。</p></div>
    <div class="inline create-actions">
      <button class="btn" :disabled="busy || !directory" @click="editLeader(undefined,'admin')"><ShieldPlus/>新增管理员</button>
      <button v-if="groups || !teams.length" class="btn primary" :disabled="busy || !directory" @click="editTeam()"><FolderPlus/>新建分组</button>
      <button v-else class="btn primary" :disabled="busy" @click="editLeader()"><UserRoundPlus/>新增组长</button>
    </div>
  </div>
  <div v-if="!directory" class="panel empty">
    <strong>{{ failed ? '读取分组失败' : '正在读取分组…' }}</strong>
    <button v-if="failed" class="btn" @click="load">重试</button>
  </div>
  <div v-else class="stack" :aria-busy="loading">
    <section class="panel portal" aria-label="后台登录入口">
      <div class="portal-row">
        <strong>后台登录入口</strong><span class="scope">{{directory.portal_url?'局域网':'仅本机'}}</span>
        <code>{{portal}}</code>
        <button class="btn small" @click="copy(portal)"><Copy/>复制入口</button>
        <a class="link" :href="portal" target="_blank" rel="noopener noreferrer">打开入口<ExternalLink/></a>
      </div>
      <small v-if="httpLAN" class="caution">局域网入口使用 HTTP 明文传输登录信息。请仅在可信网络使用，建议使用 HTTPS 地址。</small>
      <small v-else-if="!directory.portal_url">局域网入口未开启。此地址仅网关电脑可用，其他设备访问前需先启用局域网服务。</small>
    </section>
    <section class="panel">
      <div class="tabs" role="group" aria-label="管理视图">
        <button :aria-pressed="groups" @click="switchView('teams')">分组管理<span>{{teams.length}}</span></button>
        <button :aria-pressed="!groups" @click="switchView('leaders')">组长与管理员<span>{{leaders.length}}</span></button>
        <small v-if="groups">员工 {{employees.length}} 人 · 未分组 {{ungrouped}} 人</small>
      </div>
      <p v-if="failed" role="alert" class="notice">刷新失败，当前显示上次的数据。<button class="link" @click="load">重试</button></p>
      <div class="filters" v-if="groups ? teams.length : leaders.length">
        <div class="with-icon search"><Search/><input type="search" aria-label="搜索分组或账号" v-model="search" :placeholder="groups?'搜索分组、成员、组长或渠道':'搜索姓名、账号、角色或分组'"/></div>
        <select aria-label="角色或状态筛选" v-model="filter">
          <template v-if="groups">
            <option value="">全部分组</option><option value="empty">无成员</option><option value="unassigned">无在用组长</option>
          </template>
          <template v-else>
            <option value="">全部账号</option>
            <option v-for="(label,role) in roleNames" :key="role" :value="role">{{label}}</option>
            <option value="on">已启用</option><option value="off">已停用</option><option value="change">待改密</option>
          </template>
        </select>
        <button v-if="filter || search" class="link" @click="switchView(view)">清空筛选</button>
        <p class="count">共 {{count}} {{groups?'组':'个账号'}}</p>
      </div>
      <div v-if="!count" class="empty">
        <Users/>
        <template v-if="search || filter"><strong>没有符合条件的{{groups?'分组':'账号'}}</strong><button class="btn" @click="switchView(view)">清空筛选</button></template>
        <template v-else-if="groups">
          <strong>先建立分组，再给组长分配查看权限</strong>
          <p>可批量添加未分组员工，为组内成员分配共享 ChatGPT 账号和模型。</p>
          <button class="btn" :disabled="busy" @click="editTeam()"><FolderPlus/>新建分组</button>
        </template>
        <template v-else>
          <strong>还没有组长或管理员账号</strong>
          <p>组长需先分配分组。管理员可在建组前创建，自动覆盖之后的新分组。</p>
          <button v-if="teams.length" class="btn" :disabled="busy" @click="editLeader()"><UserRoundPlus/>新增组长</button>
          <button v-else class="btn" :disabled="busy" @click="editLeader(undefined,'admin')"><ShieldPlus/>新增管理员</button>
        </template>
      </div>
      <div v-else class="table-wrap">
        <table v-if="groups">
          <thead><tr><th>分组名称</th><th>成员</th><th>ChatGPT 账号 / 模型</th><th>组长</th><th class="right">操作</th></tr></thead>
          <tbody>
            <tr v-for="{t,members,owners,names,access} in teamRows.slice(offset,offset+size)" :key="t.id">
              <td><strong>{{t.name}}</strong><small v-if="t.description" class="description" :title="t.description">{{t.description}}</small></td>
              <td><span class="inline-label">成员</span>{{members.length}} 人
                <small v-if="members.length">{{members.slice(0,3).join('、')}}{{members.length>3?' 等':''}}</small></td>
              <td><span class="inline-label">ChatGPT 账号　</span>
                <span v-if="!names.length" class="muted">未分配</span>
                <template v-else>
                  <span :title="names.join('、')">{{names[0]}}{{names.length>1?' 等 '+names.length+' 个账号':''}}</span>
                  <small class="description" :title="t.models.join('、')">{{t.models.join('、') || '全部启用模型'}}</small>
                  <small v-if="access.missingIDs.length || access.missingModels.length" class="caution">有失效的账号或模型</small>
                  <small v-else-if="!access.available" class="caution">暂无可用模型</small>
                </template>
              </td>
              <td><span class="inline-label">组长</span>
                <span v-if="!owners.length" class="muted">未分配</span>
                <button v-for="l in owners" :key="l.id" class="link owner" :disabled="busy" :title="l.username" @click="editLeader(l)">
                  {{l.name}}{{l.enabled?'':'（已停用）'}}
                </button>
              </td>
              <td><div class="actions">
                <button class="link" :disabled="busy" @click="importTeam=t.id">导入员工</button>
                <button class="link" :disabled="busy" @click="editTeam(t)">编辑分组</button>
                <button class="link danger" :disabled="busy || members.length>0 || owners.length>0"
                  :title="members.length||owners.length?'请先移出所有成员并解除组长关联':'删除分组'" @click="removeTeam(t)">删除</button>
              </div></td>
            </tr>
          </tbody>
        </table>
        <table v-else>
          <thead><tr><th>姓名 / 账号</th><th>可查看的分组</th><th>查看权限</th><th>状态 / 上次登录</th><th class="right">操作</th></tr></thead>
          <tbody>
            <tr v-for="{l,names} in leaderRows.slice(offset,offset+size)" :key="l.id">
              <td><strong>{{l.name}}</strong> <span class="role-label" :class="{scope:l.role==='admin'}">{{roleNames[l.role]}}</span><small>{{l.username}}</small></td>
              <td><span class="inline-label">分组</span>{{names.join('、') || '未分配'}}<small v-if="l.role==='admin'">自动包含新增分组</small></td>
              <td><span class="inline-label">权限</span>
                <template v-if="l.role==='admin'">用量 · 费用<small>无逐条调用明细</small></template>
                <template v-else>基础流量{{l.can_view_cost?' · 费用':''}}{{l.can_view_logs?' · 调用明细':''}}</template>
              </td>
              <td><span class="tag" :class="{good:l.enabled}">{{l.enabled?'已启用':'已停用'}}</span>
                <span v-if="l.must_change" class="caution"> {{l.temporary_until && Date.parse(l.temporary_until)<=Date.now()?'临时密码已过期':'待改密'}}</span>
                <small>{{ l.last_login_at ? '上次登录 '+when(l.last_login_at) : '从未登录' }}</small></td>
              <td><div class="actions">
                <button class="link" :disabled="busy" @click="editLeader(l)">编辑权限</button>
                <button class="link" :disabled="busy" @click="resetPassword(l)">重置密码</button>
              </div></td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-if="count>size" class="pagination"><ElPagination v-model:current-page="page" layout="prev, pager, next" :page-size="size" :total="count" :pager-count="5"/></div>
      <p v-if="count" class="footnote">每名员工只能加入一个分组。报表只统计当前成员本次入组后的调用。成员移出后立即停止授权，已打开的报表会在刷新时更新。</p>
    </section>
  </div>

  <EmployeeImport v-if="importTeam" :initial-team="importTeam" :teams="teams" :people="employees" :channels="upstreams" :models="allModels"
    @done="importTeam=0" @imported="load" @refresh="load"/>
  <ElDialog v-model="teamOpen" :title="team.id?'编辑分组':'新建分组'" width="660px"
    destroy-on-close :show-close="!saving" :close-on-click-modal="false" :close-on-press-escape="!saving">
    <form class="stack" @submit.prevent="saveTeam">
      <div class="pair group-info">
        <label class="field"><span>分组名称 *</span><input autofocus required maxlength="48" placeholder="输入分组名称" v-model="team.name"/></label>
        <label class="field"><span>说明</span><input maxlength="200" placeholder="选填，最多 200 字" v-model="team.description"/></label>
      </div>
      <section class="field grants" aria-label="分组 ChatGPT 权限">
        <div class="switch-row">
          <strong>共享 ChatGPT 账号</strong>
          <span v-if="channelIDs.length" class="selection" aria-live="polite">已选 {{channelIDs.length}} 个 · {{inheriting}} 人继承</span>
        </div>
        <ElSelect v-if="accounts.size || channelIDs.length" v-model="channelIDs" multiple filterable clearable collapse-tags collapse-tags-tooltip
          :reserve-keyword="false" :disabled="saving" aria-label="共享 ChatGPT 账号" placeholder="按渠道名称、邮箱或 #编号搜索，可多选">
          <ElOption v-for="[id,a] in accounts" :key="id" :value="id" :label="a.label"/>
        </ElSelect>
        <p v-else class="hint">暂无共享账号。请先在「上游渠道」添加 ChatGPT 账号，员工专属账号仅限本人使用。</p>
        <div v-if="access.missingIDs.length" role="alert" class="notice">
          渠道 #{{access.missingIDs.join('、#')}} 已删除或无法共享。
          <button type="button" class="link danger" :disabled="saving" @click="removeMissingAccounts">移除失效账号</button>
        </div>
        <small>没选个人渠道或只选了 API Key 的成员会继承分组模型，同名模型优先走个人渠道。已选 ChatGPT 账号（含停用）或沿用旧版模型权限的成员不继承。</small>
        <template v-if="channelIDs.length">
          <div class="switch-row">
            <strong>分组模型</strong>
            <label class="inline"><input type="checkbox" v-model="limited" :disabled="saving"/>仅开放指定模型</label>
          </div>
          <ElSelect v-if="limited" v-model="models" multiple filterable clearable collapse-tags collapse-tags-tooltip :max-collapse-tags="2"
            :reserve-keyword="false" :disabled="saving" aria-label="分组模型" placeholder="请选择模型别名，可多选">
            <ElOption v-for="[alias,active] in access.aliases" :key="alias" :value="alias" :label="alias+(active?'':'（未启用）')"/>
          </ElSelect>
          <small v-else>开放所选账号当前和以后启用的全部模型。</small>
          <div v-if="access.missingModels.length" role="alert" class="notice">
            所选账号没有模型「{{access.missingModels.join('、')}}」。
            <button type="button" class="link danger" :disabled="saving" @click="removeMissingModels">移除失效模型</button>
          </div>
          <small v-else-if="access.needsModels" class="caution">请至少选择一个模型，或取消「仅开放指定模型」。</small>
          <small v-else-if="!access.available" class="caution">暂无可用模型，请检查所选账号及模型是否已启用。</small>
        </template>
      </section>
      <section class="field" aria-label="分配成员">
        <div class="switch-row"><strong>分组成员</strong><span class="selection">已选 {{selected.size}} 人<template v-if="removed"> · 将移出 {{removed}} 人</template></span></div>
        <p class="hint">调组可在「员工管理 → 编辑」直接选择新分组。组长仅能查看成员本次入组后的调用。</p>
        <div class="find">
          <div class="with-icon"><Search/><input type="search" aria-label="搜索员工" placeholder="姓名、分组或 #编号" v-model="memberSearch" @keydown.enter.prevent/></div>
          <select v-model="scope" aria-label="按成员归属筛选"><option value="">全部员工</option><option value="available">可添加</option><option value="selected">已选成员</option><option value="locked">其他组成员</option></select>
        </div>
        <div class="picker">
          <div class="bulk switch-row">
            <span>符合条件 {{visible.length}} 人 · 可操作 {{eligible.length}} 人</span>
            <button type="button" class="link" :disabled="saving || !eligible.length" @click="selected=toggleMembers(selected,visible,!allSelected)">{{allSelected?'取消全选当前结果':'全选当前结果'}}</button>
          </div>
          <div class="options">
            <label v-for="e in visible" :key="e.id" :class="{locked:e.locked,chosen:selected.has(e.id)}">
              <input type="checkbox" v-model="selected" :value="e.id" :disabled="saving || e.locked"/>
              <span>{{e.name}} <span class="muted">#{{e.id}}{{e.enabled?'':' · 已停用'}}</span>
                <small v-if="channelIDs.length && !e.locked && selected.has(e.id)" :class="{selection:e.can_inherit}">{{e.can_inherit?'继承分组模型':'保留个人权限'}}</small>
              </span>
              <span v-if="e.locked" class="muted">{{teamByID.get(e.team_id)?.name || '其他分组'}}</span>
              <span v-else-if="e.assigned" :class="selected.has(e.id)?'muted':'caution'">{{selected.has(e.id)?'本组成员':'将移出'}}</span>
              <span v-else class="muted">{{selected.has(e.id)?'将加入':'未分组'}}</span>
            </label>
            <p v-if="!visible.length">{{employees.length?'未找到符合条件的员工':'暂无员工，可先保存空组。'}}</p>
          </div>
        </div>
      </section>
      <div v-if="staleTeam || failed" role="alert" class="notice">{{failed?'刷新失败，请关闭后重试。':'分组已变更，请关闭后重新打开。'}}</div>
      <div class="footer">
        <button type="button" class="btn" :disabled="saving" @click="teamOpen=false">取消</button>
        <button class="btn primary" :disabled="busy || staleTeam || !access.valid">{{team.id?'保存更改':'创建分组'}}</button>
      </div>
    </form>
  </ElDialog>

  <ElDialog v-model="leaderOpen" :title="leader.id?'编辑账号权限':'新增'+roleNames[leader.role]" width="590px"
    destroy-on-close :show-close="!saving" :close-on-click-modal="false" :close-on-press-escape="!saving">
    <form class="stack" @submit.prevent="saveLeader">
      <div>
        <div class="pair">
          <label class="field"><span>姓名 *</span><input v-model="leader.name" required maxlength="48" placeholder="输入姓名" autofocus/></label>
          <label class="field"><span>登录账号 *</span><input v-model="leader.username" :readonly="!!leader.id" required maxlength="48" :placeholder="leader.role==='admin'?'例如 ops.manager':'例如 team.lead'" autocomplete="off" autocapitalize="none" spellcheck="false"/></label>
        </div>
        <p class="hint">{{leader.id?'登录账号不可更改。':'账号限 3–48 位，以小写字母开头，可含小写字母、数字、点、横线和下划线，不能使用 admin。'}}</p>
      </div>
      <div class="field">
        <strong>账号角色</strong>
        <div class="pair roles" role="radiogroup" aria-label="账号角色">
          <label v-for="(label,role) in roleNames" :key="role" :class="{chosen:leader.role===role}">
            <input type="radio" name="team-role" :value="role" :checked="leader.role===role" :disabled="saving" @change="changeRole(role)"/>
            {{label}}<small>{{role==='admin'?'全部分组':'指定分组'}}</small>
          </label>
        </div>
        <p v-if="leader.role==='admin'" class="hint">管理员可查看所有现有和新增分组的汇总、成员用量及费用，不含未分组员工。无权查看逐条调用明细、对话正文或修改网关设置。</p>
      </div>
      <section v-if="leader.role==='leader'" class="field">
        <div class="switch-row"><strong>可查看的分组{{leader.enabled?' *':''}}</strong>
          <button type="button" v-if="!leader.enabled && leader.team_ids.length" class="link" @click="leader.team_ids=[]">清空分组</button>
          <span class="selection">已选 {{leader.team_ids.length}} 组</span>
        </div>
        <div class="with-icon" v-if="teams.length>5 || teamSearch"><Search/><input v-model="teamSearch" type="search" aria-label="搜索分组" placeholder="搜索分组" @keydown.enter.prevent/></div>
        <div class="options picker team-options">
          <label v-for="t in matchingTeams" :key="t.id" :class="{chosen:leader.team_ids.includes(t.id)}">
            <input type="checkbox" v-model="leader.team_ids" :value="t.id" :disabled="saving"/>
            <span>{{t.name}}</span><span class="muted">{{t.member_ids.length}} 人</span>
          </label>
          <p v-if="!matchingTeams.length">{{teams.length?'没有符合条件的分组':'请先新建分组，再给组长分配权限。'}}</p>
        </div>
        <small>启用时至少选一组，停用后可清空分组。组长默认可查看成员本次入组后的基础流量，无权修改额度或密钥。</small>
      </section>
      <div class="rights">
        <template v-if="leader.role==='leader'">
          <div class="switch-row"><span>查看费用</span><ElSwitch aria-label="查看费用" v-model="leader.can_view_cost"/></div>
          <div class="switch-row"><span>查看调用明细<small>可见时间、模型、用量、状态和耗时，不含对话正文。</small></span><ElSwitch aria-label="查看调用明细" v-model="leader.can_view_logs"/></div>
        </template>
        <div class="switch-row"><span>启用账号</span><ElSwitch aria-label="启用账号" v-model="leader.enabled"/></div>
        <small>{{leader.id?'修改权限或启停账号后，原登录会话将失效。':'创建后生成临时密码，24 小时内有效，首次登录须修改。'}}</small>
      </div>
      <div v-if="staleLeader || failed" role="alert" class="notice">{{failed?'刷新失败，请关闭后重试。':'账号已变更，请关闭后重新打开。'}}</div>
      <div class="footer">
        <button type="button" class="btn" :disabled="saving" @click="leaderOpen=false">取消</button>
        <button class="btn primary" :disabled="busy || staleLeader">{{leader.id?'保存更改':'创建并生成临时密码'}}</button>
      </div>
    </form>
  </ElDialog>

  <ElDialog v-if="receipt" :model-value="true" :title="roleNames[receipt.role]+'临时密码'" width="520px"
    :show-close="false" :close-on-click-modal="false" :close-on-press-escape="false">
    <div class="stack">
      <div class="notice">临时密码仅显示一次，24 小时内有效。请单独安全交给账号本人，首次登录必须修改密码。<template v-if="!receipt.enabled">该账号已停用，启用后方可登录。</template></div>
      <div v-for="field in [{label:'登录入口',value:portal},{label:'登录账号',value:receipt.username},{label:'临时密码',value:receipt.password}]" :key="field.label" class="field">
        <span>{{field.label}}</span>
        <div class="inline"><input readonly :aria-label="field.label" :value="field.value"/>
          <button class="btn" :aria-label="'复制'+field.label" @click="copy(field.value)"><Copy/>复制</button>
        </div>
      </div>
      <p v-if="!directory?.portal_url" class="caution">当前入口只能在网关电脑打开，请勿将本机地址发给其他设备。</p>
      <p v-else-if="httpLAN" class="caution">此入口使用 HTTP 明文传输登录信息，仅限可信局域网。</p>
      <div class="footer"><button class="btn primary" @click="receipt=undefined">已保存，关闭</button></div>
    </div>
  </ElDialog>
</template>

<style scoped>
.create-actions{flex-wrap:wrap;flex-shrink:0;max-width:100%}
.role-label{font-size:12px;color:var(--muted);white-space:nowrap}
.roles label{display:flex;align-items:center;gap:8px;border:1px solid var(--border);border-radius:8px;cursor:pointer;padding:12px}
.roles label.chosen{background:#ecf8f4;color:var(--primary);border-color:var(--primary)}
.roles input{flex:none;width:16px;height:16px;padding:0;margin:0;cursor:pointer;accent-color:var(--primary)}
.roles input:focus-visible{outline:2px solid var(--primary);outline-offset:2px}
.roles small{margin-left:auto}
.portal{padding:15px 22px}
.portal-row,.tabs,.tabs button{display:flex;align-items:center}
.portal-row{gap:12px;flex-wrap:wrap}
.portal-row code{flex:1 1 210px;overflow-wrap:anywhere;color:var(--soft);user-select:all}
.scope,.tabs span{font-size:12px;background:#eff3f6;color:var(--soft);border-radius:6px;padding:3px 7px}
.portal small{margin-top:6px}
.tabs{padding:0 22px;gap:26px;border-bottom:1px solid var(--border)}
.tabs button{gap:8px;min-height:54px;color:var(--muted);font-weight:500;border-bottom:2px solid transparent}
.tabs button[aria-pressed=true]{color:var(--primary);border-color:currentColor}
.tabs button[aria-pressed=true] span,.scope{color:var(--primary);background:#e5f4ef}
.tabs small{margin-left:auto}
.notice .link{display:inline-flex}
.muted,.footnote,.bulk{color:var(--muted);font-size:13px}
.footnote{padding:13px 22px;border-top:1px solid var(--border)}
.caution{color:#91600f}
td{max-width:260px;white-space:normal;overflow-wrap:anywhere;line-height:1.6}
td:last-child{max-width:none;width:1%}
.description{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.owner{display:inline-flex;white-space:normal;min-height:24px;text-align:left;overflow-wrap:anywhere}
.owner+.owner{margin-left:10px}
.inline-label{display:none}
.selection{color:var(--primary);font-size:13px}
.grants .switch-row{flex-wrap:wrap}
.grants .inline{font-size:13px;cursor:pointer}
.grants :deep(.el-select__wrapper){min-height:38px}
.grants :deep(input.el-select__input){height:22px;line-height:22px;border:none;padding:0;background:none;box-shadow:none}
.find{display:grid;grid-template-columns:minmax(0,1fr) minmax(130px,30%);gap:10px}
.picker{border:1px solid var(--border);border-radius:9px;overflow:hidden}
.bulk{padding:5px 13px;background:#f7f9fa;border-bottom:1px solid var(--border)}
.options{max-height:240px;overflow:auto;overscroll-behavior:contain}
.options label{display:grid;grid-template-columns:auto minmax(0,1fr) minmax(0,auto);gap:11px;align-items:center;padding:9px 13px;cursor:pointer;overflow-wrap:anywhere}
.options label+label{border-top:1px solid var(--border)}
.options label:hover{background:#f7faf9}
.options label.chosen{background:#ecf8f4}
.options label.locked{color:var(--muted);background:#f8f9fa;cursor:not-allowed}
.options input{margin:0;cursor:inherit}
.options label>span:last-child{max-width:180px;font-size:12px;text-align:right}
.options p{text-align:center;padding:18px}
.team-options{max-height:165px}
.team-options label{min-height:41px}
.rights .switch-row{padding:4px 0}
.rights .switch-row+.switch-row{border-top:1px solid var(--border)}
@media(max-width:760px){
  table,tbody{display:block}
  thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
  tbody tr{display:grid;grid-template-columns:minmax(0,1fr);gap:9px;padding:16px;border-top:1px solid var(--border)}
  tbody tr td,tbody tr td:first-child,tbody tr td:last-child{padding:0;border:0;max-width:none;width:100%}
  .inline-label{display:inline-block;min-width:38px;color:var(--muted)}
  .actions{justify-content:flex-start;gap:22px}
  .portal,.footnote{padding:14px 16px}
  .portal-row{gap:8px 12px}
  .portal-row code{flex-basis:100%}
  .pagination{justify-content:center;padding:12px 4px;overflow:auto}
}
@media(max-width:540px){
  .tabs{padding:0 15px;flex-wrap:wrap;gap:0 16px}
  .tabs small{width:100%;margin:8px 0 10px}
  .filters select{flex:1}
  .count{display:none}
  .pair{grid-template-columns:minmax(0,1fr) minmax(0,1fr)}
  .find,.pair.group-info{grid-template-columns:minmax(0,1fr)}
  .roles label{flex-wrap:wrap;gap:5px;padding:9px}
  .roles small{width:100%;padding-left:21px}
  .bulk{flex-wrap:wrap;gap:0 6px;font-size:12px;padding:7px 10px}
  .options label{padding:9px 10px;gap:8px}
  .options label>span:last-child{max-width:90px}
}
</style>
