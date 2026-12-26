import assert from 'node:assert/strict';
import { readState, writeState, clearState } from '../storage.js';
class FakeStorage { data=new Map(); getItem(k){return this.data.has(k)?this.data.get(k):null} setItem(k,v){this.data.set(k,String(v))} removeItem(k){this.data.delete(k)} }
globalThis.localStorage=new FakeStorage();
const state={connections:[],value:'一'};
assert.deepEqual(readState(),{ok:true,state:null});
const first=writeState(state,0);assert.equal(first.ok,true);
assert.deepEqual(readState().state,state);
assert.equal(writeState({...state,value:'二'},0).stale,true,'过期版本不能覆盖');
const second=writeState({...state,value:'二'},first.revision);assert.equal(second.ok,true);
assert.equal(readState().state.value,'二');
localStorage.setItem('letters.demo.v1','{bad json');assert.equal(readState().ok,false,'损坏数据不静默覆盖');
assert.equal(clearState().ok,true);assert.equal(readState().state,null);
console.log('Storage checks passed: 8');
