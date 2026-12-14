/** installed.test.mjs exercises only the packed public facade against loopback
 * HTTP. It verifies wire failure handling, source identity, response bounds and
 * runtime isolation without importing the owner's authored source directory.
 */
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import { createNativeClient, NativeClientError } from '@get-tok/native-client'

// Fixed synthetic identities exercise string precision and the approved capability set.
const connection = {contractVersion:1,accountId:'9007199254740993',grantId:'g'.repeat(32),installationId:'i'.repeat(32),revision:1,capabilities:['subscription:read','models:read','usage:read','recipients:manage']}

test('installed service calls retain exact identity and preserve typed refusal',async()=>{
 const requests=[]
 const server=createServer((request,response)=>{
  requests.push({url:request.url,authorization:request.headers.authorization})
  response.setHeader('Content-Type','application/json')
  if(request.headers.authorization!=='Bearer synthetic-native-token') {response.writeHead(401);response.end(JSON.stringify({code:401,reason:'NATIVE_AUTHORIZATION_REQUIRED',message:'Connect again'}));return}
  if(request.url==='/api/v1/native/connection'){response.end(JSON.stringify({code:0,data:connection}));return}
  if(request.url.startsWith('/api/v1/native/recipients/')){response.end(JSON.stringify({code:0,data:{analyticsStatus:'available',timezone:'UTC',model_stats:[]}}));return}
  response.writeHead(503);response.end(JSON.stringify({code:503,reason:'ANALYTICS_UNAVAILABLE',message:'Unavailable'}))
 })
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve))
 try {
  const client=createNativeClient({baseUrl:`http://127.0.0.1:${server.address().port}`})
  await assert.rejects(client.connection('wrong'),error=>error instanceof NativeClientError&&error.reason==='NATIVE_AUTHORIZATION_REQUIRED')
  assert.equal((await client.connection('synthetic-native-token')).accountId,'9007199254740993')
  await client.usage('synthetic-native-token','b'.repeat(32),{startDate:'2026-12-01',endDate:'2026-12-02',keyId:'9007199254740995'})
  assert.equal(new URL(requests.at(-1).url,'http://fixture.invalid').searchParams.get('key_id'),'9007199254740995')
  await assert.rejects(client.status('synthetic-native-token'),error=>error instanceof NativeClientError&&error.status===503)
  assert.equal(requests.length,4,'failures never trigger mutation or token retries')
 } finally {await new Promise(resolve=>server.close(resolve));server.closeAllConnections()}
})

test('invalid amounts, unsafe revisions and foreign gateways stay unusable',async()=>{
 const reply=data=>async()=>new Response(JSON.stringify({code:0,data}),{headers:{'Content-Type':'application/json'}})
 const base={contractVersion:1,observedAt:'2026-12-06T00:00:00Z',accountId:connection.accountId,grantId:connection.grantId,fundingMode:'subscription',available:true,reason:null,subscription:null,windows:[{kind:'paid_period',unit:'USD',startsAt:'2026-12-01T00:00:00Z',endsAt:'2027-01-01T00:00:00Z',limit:'10.00000000',used:'3.00000000',remaining:'7.00000000',unlimited:false}],freshness:'current'}
 const valid=createNativeClient({baseUrl:'https://native.invalid',transport:reply(base)})
 assert.equal((await valid.status('synthetic')).windows[0].remaining,'7.00000000')
 const canceled={...base,subscription:{id:'1',planId:'2',planName:'Purchased original',status:'active',startsAt:base.windows[0].startsAt,endsAt:base.windows[0].endsAt,renewalStatus:'cancel_scheduled',cancellationEffectiveAt:'2027-01-03T00:00:00Z'}}
 assert.equal((await createNativeClient({baseUrl:'https://native.invalid',transport:reply(canceled)}).status('synthetic')).subscription.cancellationEffectiveAt,'2027-01-03T00:00:00Z')
 await assert.rejects(createNativeClient({baseUrl:'https://native.invalid',transport:reply({...canceled,subscription:{...canceled.subscription,cancellationEffectiveAt:'tomorrow'}})}).status('synthetic'),error=>error.reason==='NATIVE_INVALID_RESPONSE')
 const invalid={...base,windows:[{...base.windows[0],remaining:'NaN'}]}
 await assert.rejects(createNativeClient({baseUrl:'https://native.invalid',transport:reply(invalid)}).status('synthetic'),error=>error.reason==='NATIVE_INVALID_RESPONSE')
 await assert.rejects(createNativeClient({baseUrl:'https://native.invalid',transport:reply({...connection,revision:9007199254740992})}).connection('synthetic'),error=>error.reason==='NATIVE_INVALID_RESPONSE')
 const models={contractVersion:1,observedAt:base.observedAt,models:[{id:'fixture/model',displayName:'Fixture',groupId:'1',groupName:'Economy',subscriptionId:'1',runtimeId:'opencode',protocol:'openai-chat',endpoint:'https://foreign.invalid/v1',available:true,reason:null}]}
 await assert.rejects(createNativeClient({baseUrl:'https://native.invalid',transport:reply(models)}).models('synthetic'),error=>error.reason==='NATIVE_INVALID_RESPONSE')
})

// Named profiles carry display metadata beside exact, precision-safe identities.
// The installed client retains labels and accepts older catalogs while rejecting malformed optional metadata.
test('installed model catalogs preserve profile labels and older unlabeled responses',async()=>{
 const model={id:'fixture/model',displayName:'Fixture',groupId:'9007199254740993',groupName:'Эконом',subscriptionId:'9007199254740995',runtimeId:'opencode',protocol:'openai-chat',endpoint:'https://native.invalid/v1',available:true,reason:null}
 const catalog={contractVersion:1,observedAt:'2026-12-12T00:00:00Z',models:[model,{...model,groupId:'9007199254740994',groupName:'Standard'}]}
 // reply emits one native success envelope through the installed consumer transport.
 const reply=data=>async()=>new Response(JSON.stringify({code:0,data}),{headers:{'Content-Type':'application/json'}})
 const client=createNativeClient({baseUrl:'https://native.invalid',transport:reply(catalog)})
 assert.deepEqual((await client.models('synthetic')).models,catalog.models)
 const {groupName:_label,...legacy}=model
 const oldClient=createNativeClient({baseUrl:'https://native.invalid',transport:reply({...catalog,models:[legacy]})})
 assert.equal((await oldClient.models('synthetic')).models[0].groupName,undefined)
 for(const groupName of [null,1,'','x'.repeat(4097)]) {
  const invalid=createNativeClient({baseUrl:'https://native.invalid',transport:reply({...catalog,models:[{...model,groupName}]})})
  await assert.rejects(invalid.models('synthetic'),error=>error.reason==='NATIVE_INVALID_RESPONSE')
 }
})

test('response bounds, redirect refusal, cancellation and package isolation are real',async()=>{
 const huge=createNativeClient({baseUrl:'https://native.invalid',transport:async(_url,options)=>{assert.equal(options.redirect,'error');assert.equal(options.credentials,'omit');return new Response('x'.repeat(1_048_577))}})
 await assert.rejects(huge.connection('synthetic'),error=>error.reason==='NATIVE_RESPONSE_TOO_LARGE')
 const controller=new AbortController();controller.abort()
 const canceled=createNativeClient({baseUrl:'https://native.invalid',transport:async(_url,options)=>{options.signal.throwIfAborted();throw new Error('unreachable')}})
 await assert.rejects(canceled.connection('synthetic',controller.signal),error=>error.name==='AbortError')
 await assert.rejects(import('@get-tok/native-client/dist/index.js'),error=>error.code==='ERR_PACKAGE_PATH_NOT_EXPORTED')
 await assert.rejects(import('@agent-teams/engineering-foundation'),error=>error.code==='ERR_MODULE_NOT_FOUND')
})
