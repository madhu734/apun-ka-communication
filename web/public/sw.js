self.addEventListener('install',event=>event.waitUntil(self.skipWaiting()));
self.addEventListener('activate',event=>event.waitUntil(clients.claim()));

function viewingChat(client,id){
 return new Promise(resolve=>{
  const channel=new MessageChannel();
  const finish=visible=>{clearTimeout(timer);channel.port1.close();resolve(visible)};
  const timer=setTimeout(()=>finish(false),600);
  channel.port1.onmessage=e=>finish(e.data===true);
  try{client.postMessage({type:'chat-visible',id},[channel.port2])}catch{finish(false)}
 });
}

self.addEventListener('push',event=>{
 const p=event.data?.json();
 if(!p||Date.parse(p.expiresAt)<=Date.now())return;
 event.waitUntil((async()=>{
  if(p.event==='call_ended'){
   const ringing=await self.registration.getNotifications({tag:'incoming_call:'+p.id});
   ringing.forEach(n=>n.close());
   return;
  }
  if(p.event==='new_message'){
   const windows=await clients.matchAll({type:'window',includeUncontrolled:true});
   const visible=windows.filter(w=>w.visibilityState==='visible'&&w.focused);
   if((await Promise.all(visible.map(w=>viewingChat(w,p.id)))).some(Boolean))return;
  }
  const call=p.event==='incoming_call';
  await self.registration.showNotification(call?'Incoming call':'New message',{
   body:'Open Apun Ka Communication',tag:p.event+':'+p.id,icon:'/mark.svg',data:p
  });
 })());
});
self.addEventListener('notificationclick', event=>{
  event.notification.close();
  event.waitUntil((async()=>{
    const windows=await clients.matchAll({type:'window',includeUncontrolled:true});
    if(windows[0]){await windows[0].focus();windows[0].postMessage('sync');}
    else await clients.openWindow('/');
  })());
});
