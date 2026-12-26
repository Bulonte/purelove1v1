import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { setTimeout as delay } from 'node:timers/promises';
import { randomBytes, randomUUID } from 'node:crypto';
import mysql from 'mysql2/promise';

const port=Number(process.env.TEST_PORT||18765),sessionSecret=randomBytes(32).toString('hex');
const env={...process.env,HOST:'127.0.0.1',PORT:String(port),SESSION_SECRET:sessionSecret,DB_HOST:process.env.DB_HOST||'127.0.0.1',DB_PORT:process.env.DB_PORT||'3306',DB_USER:process.env.DB_USER||'',DB_PASSWORD:process.env.DB_PASSWORD||'',DB_NAME:process.env.DB_NAME||'jianzhi'};
if(!env.DB_USER||!env.DB_PASSWORD)throw new Error('API integration test needs DB_USER and DB_PASSWORD in .env');
const db=mysql.createPool({host:env.DB_HOST,port:Number(env.DB_PORT),user:env.DB_USER,password:env.DB_PASSWORD,database:env.DB_NAME,charset:'utf8mb4'});
const server=spawn(process.execPath,['server.js'],{env,stdio:'ignore'}),createdIds=[];
async function waitServer(){for(let attempt=0;attempt<60;attempt++){try{if((await fetch(`http://127.0.0.1:${port}/api/health`)).ok)return;}catch{}await delay(250);}throw new Error('API server did not become ready');}
async function call(path,{method='GET',body,cookie,expected}={}){const headers={'Content-Type':'application/json'};if(cookie)headers.Cookie=`jianzhi_session=${cookie}`;const response=await fetch(`http://127.0.0.1:${port}${path}`,{method,headers,body:body===undefined?undefined:JSON.stringify(body)});let json={};try{json=await response.json();}catch{}if(expected&&response.status!==expected)throw new Error(`${method} ${path}: expected ${expected}, got ${response.status}: ${json.error||''}`);return{status:response.status,json,cookie:response.headers.get('set-cookie')?.match(/jianzhi_session=([^;]+)/)?.[1]};}
const payload=label=>({username:`test_${label}_${randomUUID().slice(0,8)}`,password:'test-password-2026',name:`Test ${label}`,adult:true});
const terms=exclusive=>({intention:'serious',exclusive,contact:'planned',privateBoundary:'private',exit:'either can end'});
try{
  await waitServer();
  const aData=payload('a'),bData=payload('b'),cData=payload('c'),sessions={};
  for(const [label,data] of [['a',aData],['b',bData],['c',cData]]){const result=await call('/api/auth/register',{method:'POST',body:data,expected:201});sessions[label]=decodeURIComponent(result.cookie);createdIds.push(result.json.user.id);}
  assert.equal((await call('/api/bootstrap',{cookie:sessions.a,expected:200})).json.user.username,aData.username);
  const story=(await call('/api/stories',{method:'POST',cookie:sessions.a,body:{prompt:0,title:'API integration story',body:'This is a sufficiently long test story about care and an ordinary weekend.',alias:'匿名来信'},expected:201})).json.id;
  await call(`/api/stories/${story}/responses`,{method:'POST',cookie:sessions.b,body:{quote:'ordinary weekend',body:'I also value clear plans and kind communication.'},expected:201});
  await call(`/api/stories/${story}/responses`,{method:'POST',cookie:sessions.c,body:{quote:'ordinary weekend',body:'C also responded to this story for the pending invitation case.'},expected:201});
  const invite=(await call('/api/connections',{method:'POST',cookie:sessions.a,body:{storyId:story,targetUserId:createdIds[1],invitation:'Would you like to continue getting to know each other?'},expected:201})).json.id;
  // 在 A-B 尚未 active 前建立一条 A→C 的待处理邀请，用于验证“对方进入 active 后不能再接受”
  const pending=(await call('/api/connections',{method:'POST',cookie:sessions.a,body:{storyId:story,targetUserId:createdIds[2],invitation:'Pending invitation before A-B became active'},expected:201})).json.id;
  await call(`/api/connections/${pending}/accept`,{method:'POST',cookie:sessions.c,body:{terms:terms(true)},expected:200});
  await call(`/api/connections/${invite}/accept`,{method:'POST',cookie:sessions.b,body:{terms:terms(false)},expected:200});
  await call(`/api/connections/${invite}/messages`,{method:'POST',cookie:sessions.a,body:{body:'blocked before both confirmations'},expected:403});
  await call(`/api/connections/${invite}/confirm`,{method:'POST',cookie:sessions.a,body:{},expected:200});
  await call(`/api/connections/${invite}/confirm`,{method:'POST',cookie:sessions.b,body:{},expected:200});
  await call(`/api/connections/${invite}/messages`,{method:'POST',cookie:sessions.a,body:{body:'allowed after both confirmations'},expected:201});
  assert.equal((await call('/api/bootstrap',{cookie:sessions.b,expected:200})).json.connections.find(item=>item.id===invite).messages.length,1);
  // A-B 已 active：任何一方都不能再发起新邀请
  const storyC=(await call('/api/stories',{method:'POST',cookie:sessions.b,body:{prompt:1,title:'Second test story',body:'This is another sufficiently long story posted for exclusivity testing.',alias:'匿名来信'},expected:201})).json.id;
  await call(`/api/stories/${storyC}/responses`,{method:'POST',cookie:sessions.c,body:{quote:'exclusivity testing',body:'I am responding to test an exclusivity conflict.'},expected:201});
  await call('/api/connections',{method:'POST',cookie:sessions.c,body:{storyId:storyC,invitation:'Should be blocked because B is active'},expected:409});
  await call('/api/connections',{method:'POST',cookie:sessions.b,body:{storyId:storyC,targetUserId:createdIds[2],invitation:'B cannot invite C while active with A'},expected:409});
  // A-B 激活后，A↔C 尚未完成的关系被自动关闭并记录原因
  const autoClosed=(await call('/api/bootstrap',{cookie:sessions.c,expected:200})).json.connections.find(item=>item.id===pending);
  assert.equal(autoClosed.status,'ended');assert.equal(autoClosed.endReason,'partner_active');assert.ok(autoClosed.endedAt);
  await call(`/api/connections/${invite}/end`,{method:'POST',cookie:sessions.b,expected:200});
  const ended=(await call('/api/bootstrap',{cookie:sessions.a,expected:200})).json.connections.find(item=>item.id===invite);
  assert.equal(ended.endReason,'ended_by_user');assert.equal(ended.endedBy,createdIds[1]);assert.ok(ended.endedAt);
  await call(`/api/connections/${invite}/messages`,{method:'POST',cookie:sessions.a,body:{body:'should be denied after ending'},expected:409});
  const login=await call('/api/auth/login',{method:'POST',body:{username:aData.username,password:aData.password},expected:200});assert.ok(login.cookie);
  console.log('API integration checks passed: register/login, identity isolation, story/reply, invitation, consent gate, message sync, active-relation invitation lock, exclusivity, unilateral end.');
}catch(error){console.error(error);process.exitCode=1;}finally{
  if(createdIds.length)try{await db.execute(`DELETE FROM users WHERE id IN (${createdIds.map(()=>'?').join(',')})`,createdIds);}catch(error){console.error('Test cleanup error:',error.message);process.exitCode=1;}
  await db.end();server.kill('SIGTERM');
}
