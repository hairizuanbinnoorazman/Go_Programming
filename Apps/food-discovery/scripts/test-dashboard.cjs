// Execute the shipped dashboard script with a minimal DOM and behavioral fixtures.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const row=(name,opening_date,first_seen,menu_items=[])=>({name,opening_date,opening_url:'https://example.com/opening',first_seen,city:'Singapore',address:'A',maps_url:'https://www.google.com/maps/search/?api=1&query=A',maps_label:'View address on Google Maps',category:'Directory find',references:[],menus:[],menu_items});
const DATA={generated:'2026-12-23',health:[],seasonal:[],restaurants:[row('Unknown New','','2026-12-20'),row('A Older','2025-01-01',''),row('Z Newer','2026-12-01','',[{name:'Truffle Mushroom Ramen',price:'$14.90',currency:'SGD'}]),row('Unknown Old','','2026-01-01')]};
const nodes={};for(const key of ['city','view','sort','menuOnly','search','stamp','context','count','cards','health'])nodes[key]={value:'',checked:false,textContent:'',innerHTML:'',addEventListener(){}};
nodes.city.value='All cities';nodes.view.value='discover';nodes.sort.value='opening';
const document={querySelector:s=>nodes[s.slice(1)],getElementById:s=>nodes[s]};
const html=fs.readFileSync(require('node:path').join(__dirname,'..','template.html'),'utf8');
const script=html.match(/<script>([\s\S]*?)<\/script>/)[1].replace('const DATA=__DATA__;','const DATA='+JSON.stringify(DATA)+';');
const context=vm.createContext({document,console});vm.runInContext(script,context);
const order=()=>[...nodes.cards.innerHTML.matchAll(/<h3>(.*?)<\/h3>/g)].map(m=>m[1]);
assert.match(nodes.cards.innerHTML,/View address on Google Maps/);
assert.deepEqual(order(),['Z Newer','A Older','Unknown New','Unknown Old']);
nodes.sort.value='name';vm.runInContext('render()',context);assert.deepEqual(order(),['A Older','Unknown New','Unknown Old','Z Newer']);
nodes.sort.value='discovery';vm.runInContext('render()',context);assert.equal(order()[0],'Unknown New');
nodes.search.value='truffle';vm.runInContext('render()',context);assert.deepEqual(order(),['Z Newer']);assert.match(nodes.cards.innerHTML,/Truffle Mushroom Ramen/);assert.match(nodes.cards.innerHTML,/1 matching/);
nodes.search.value='';nodes.menuOnly.checked=true;vm.runInContext('render()',context);assert.deepEqual(order(),['Z Newer']);
nodes.menuOnly.checked=false;nodes.sort.value='opening';vm.runInContext('render()',context);assert.match(nodes.context.textContent,/unknown opening dates/);
console.log('Dashboard menu search, menu filter and date sorting passed.');
