import assert from 'node:assert/strict';
import { pairKey,currentAgreement,proposalConflicts,canConfirm,confirmProposal,proposeTerms,canMessage,closeConnection,visibleProfile,makeNoteDraft } from '../domain.js';
import { createEmpty } from '../seed.js';
const at='2026-12-26T10:00:00.000Z',terms={intention:'认真恋爱',exclusive:false,contact:'提前约好',privateBoundary:'不转发私聊',exit:'任一方可结束'};
function relation(id,members,status='active',exclusive=false){return{id,members,status,activeVersion:1,agreements:[{version:1,terms:{...terms,exclusive},confirmed:[...members],at}],proposal:null,events:[],messages:[]};}
assert.equal(pairKey('a','b'),pairKey('b','a'));
assert.equal(canMessage({status:'negotiating',members:['a','b']},'a'),false);
assert.equal(canMessage({status:'active',members:['a','b']},'c'),false);
assert.equal(canMessage({status:'active',members:['a','b']},'a'),true);
const state=createEmpty(),connection=relation('ab',['a','b'],'negotiating');connection.activeVersion=null;connection.agreements=[];connection.proposal={version:1,terms:{...terms,exclusive:true},confirmed:[],proposedBy:'a',at};state.connections.push(connection);
assert.equal(canConfirm(state,connection,'a'),true);assert.equal(confirmProposal(state,'ab','a',at).ok,true);assert.equal(canConfirm(state,connection,'a'),false);assert.equal(connection.status,'negotiating');assert.equal(confirmProposal(state,'ab','b',at).active,true);assert.equal(canMessage(connection,'a'),true);
state.connections.push(relation('cd',['c','d']));const conflict=relation('ac',['a','c'],'negotiating');conflict.activeVersion=null;conflict.agreements=[];conflict.proposal={version:1,terms:{...terms,exclusive:true},confirmed:[],proposedBy:'a',at};state.connections.push(conflict);assert.equal(proposalConflicts(state,conflict,conflict.proposal.terms),true);assert.equal(canConfirm(state,conflict,'a'),false);
assert.equal(proposeTerms(connection,'a',{...terms,contact:'临时变化及时沟通'},at),true);assert.equal(connection.proposal.confirmed.length,0);assert.equal(currentAgreement(connection).terms.contact,'提前约好');assert.equal(closeConnection(connection,'b',at),true);assert.equal(canMessage(connection,'a'),false);assert.equal(connection.messages.length,0);
const profile={id:'b',preferences:{contact:{value:'提前约好',visibility:'仅自己'},conflict:{value:'先冷静',visibility:'互选后'}}};assert.deepEqual(visibleProfile(profile,'a','interaction'),{});assert.deepEqual(visibleProfile(profile,'a','active'),{conflict:'先冷静'});
assert.equal(makeNoteDraft({noteInputs:{cared:'记住小事',needs:'先听我说完'}}),'我比较容易从记住小事这样的细节里感到被在意。\n当我不舒服时，我会希望对方先听我说完。');
console.log('Domain checks passed: 15');
