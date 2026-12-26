import { PROMPTS } from './domain.js';
const stamp=Date.now();
const ago=hours=>new Date(stamp-hours*3_600_000).toISOString();
const field=(value,visibility='互动后')=>({value,visibility});
const profiles=[
 {id:'a',name:'林舟',initial:'林',preferences:{intention:field('认真恋爱','互选后'),exclusivity:field('愿意讨论平台内排他','互选后'),contact:field('提前约好的稳定联系'),conflict:field('先听完彼此，再一起找办法','互选后'),boundary:field('不舒服时可以暂停，晚些时候再继续','仅自己'),invitation:field('我想继续认识你','互动后')},noteInputs:{cared:'对方提前说好周末会来找我',needs:'先听我说完，再问我现在想要什么'},stories:[]},
 {id:'b',name:'小满',initial:'满',preferences:{intention:field('认真恋爱','互选后'),exclusivity:field('希望先谈清楚再决定是否排他','互选后'),contact:field('提前约好，临时有变化时告诉我'),conflict:field('能当天开始聊就很好，但也接受先冷静','互选后'),boundary:field('不把私聊内容公开','仅自己')},noteInputs:{cared:'对方记住我随口提过的小事',needs:'给我一点安静时间，再约个时间说开'},stories:[]},
 {id:'c',name:'阿禾',initial:'禾',preferences:{intention:field('认真恋爱','互选后'),exclusivity:field('愿意在确认后约定平台内排他','互选后'),contact:field('忙的时候提前告诉对方'),conflict:field('有分歧时愿意约定时间继续谈','互动后'),boundary:field('不在关系外转发对方的故事','仅自己')},noteInputs:{cared:'对方忙时依然清楚告诉我会在什么时候回来',needs:'确认好我们都会回到这次对话'},stories:[]}
];
const story=(id,author,prompt,title,body,hours)=>({id,author,prompt,title,body,createdAt:ago(hours),alias:'匿名来信',seeded:true,deleted:false});
const stories=[
 story('s1','b',0,'那是一句很普通的“我记得”','有一次我只是随口说，最近总是忘记带伞。后来某个下雨的下午，对方没有说什么特别的话，只是把伞往我这边挪了一点。\n\n我当时忽然觉得，被放在心上有时不是很大的安排，而是有人真的记住了你说过的小事。',3),
 story('s2','c',2,'忙碌的时候，也可以给一个确定的时间','那段时间我很忙，几乎没有时间回复消息。对方没有要求我一直在线，只提前告诉我周末会来找我，想一起散散步。\n\n后来我发现，比起随时随地的陪伴，我更需要的是一份可以期待的确定感。',7),
 story('s3','a',1,'先听完，再一起想办法','有次我们对一件事的看法完全不同。我本来以为那天会不欢而散，没想到对方先问我：“你愿意先把最担心的部分讲完吗？”\n\n我们没有立刻得出一样的答案，但我觉得自己被认真听见了。',12),
 story('s4','a',3,'记得回来继续说','我有时需要一点时间整理情绪。让我安心的不是对方马上说服我，而是我们能约好一个时间，等彼此准备好了再回来把话说完。',19)
];
function emptyState(){return{users:structuredClone(profiles),stories:[],responses:[],reactions:[],connections:[],blocks:[],reports:[],notes:[],shares:[],activeActor:'a',onboardingDone:false};}
export function createSeed(){return{...emptyState(),stories:structuredClone(stories)};}
export function createEmpty(){return emptyState();}
export function promptText(index){return PROMPTS[index]||PROMPTS[0];}
