'use strict';
(() => {
 let openProtectedBrowser = location.search === '?browser=1';
 const el = id => document.getElementById(id);
 const sections = ['preflight','choose','credentials','trust','install','ready'];
 const phases = {updating:'Обновляем сервер и проверяем соединение…',checking:'Проверяем Docker или Podman…',connecting:'Подключаемся к серверу…',reconnecting:'Восстанавливаем соединение…',building:'Собираем защищённое окружение. Первая сборка может занять несколько минут…',installing:'Настраиваем сервер…','starting-worker':'Запускаем защищённое окружение…',recovering:'Восстанавливаем соединение…',attaching:'Проверяем защищённое соединение…',saving:'Сохраняем профиль…',launching:'Открываем терминал…',disconnecting:'Отключаемся…'};
 let csrf='', checked=false, lastState='', profilesLoaded=false, stopped=false, currentView='';
 const language = el('language');
 const translate = text => language.value === 'en' && Object.hasOwn(relayEnglish, text) ? relayEnglish[text] : text;
 // Capture only the original UI text. Never translate user data or replace form controls.
 const labels = [];
 const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_TEXT);
 while (walker.nextNode()) {
  const node = walker.currentNode;
  if (Object.hasOwn(relayEnglish, node.data)) labels.push([node, node.data]);
 }
 let lastError = '', progress = '', finished = false;
 function showError(text) {
  lastError = text;
  el('error').textContent = translate(text);
  el('error').hidden = !text;
 }
 let releaseStatus, deferredID;
 function renderRelease(s) {
  releaseStatus = s;
  const version = s.serverVersion;
  el('server-version').textContent = version === 'legacy' ? translate('Без метки версии') :
   version ? 'v' + version : translate('Версия недоступна');
  el('bundle-version').textContent = s.bundleVersion ? 'v' + s.bundleVersion : '';
  el('update-offer').hidden = !s.canUpdate || deferredID === s.id || s.operation.busy;
  el('show-update').hidden = !s.canUpdate || deferredID !== s.id || s.operation.busy;
  el('update-complete').hidden = s.operation.phase !== 'updating' || s.operation.busy ||
   !!s.operation.error || !version || version !== s.bundleVersion;
 }
 el('update-later').addEventListener('click', () => {
  deferredID = releaseStatus.id;
  renderRelease(releaseStatus);
 });
 el('show-update').addEventListener('click', () => {
  deferredID = null;
  renderRelease(releaseStatus);
 });
 el('update-server').addEventListener('click', () => {
  const s = releaseStatus;
  if (s?.canUpdate && !s.operation.busy && window.confirm(translate('Обновить сервер? Активные запросы могут прерваться.'))) {
   perform('/api/update', {id:s.id, version:s.serverVersion});
  }
 });
 function renderLanguage() {
  document.documentElement.lang = language.value;
  language.setAttribute('aria-label', translate('Язык'));
  if (finished) {
   document.querySelector('main').textContent = translate('Relay завершён. Вкладку можно закрыть.');
  } else {
   if (releaseStatus) renderRelease(releaseStatus);
   el('browser').title = translate('Защищённый браузер');
   el('progress').textContent = translate(progress);
   showError(lastError);
  }
  for (const [node, original] of labels) node.data = translate(original);
 }
 // Relay uses a different loopback port after restart. Store only the locale.
 try {
  language.value = document.cookie.split('; ').includes('relay_ui_lang=en') ? 'en' : 'ru';
 } catch { language.value = 'ru'; }
 renderLanguage();
 language.addEventListener('change', () => {
  renderLanguage();
  try {
   document.cookie = 'relay_ui_lang=' + language.value + '; Path=/; Max-Age=31536000; SameSite=Strict';
  } catch { /* The current tab still works when cookies are restricted. */ }
 });
 async function request(path, body) {
  const options={cache:'no-store'};
  if(body!==undefined){options.method='POST';options.headers={'Content-Type':'application/json','X-CSRF-Token':csrf};options.body=JSON.stringify(body)}
  const response=await fetch(path,options);if(!response.ok){let message=await response.text();throw new Error(message.trim()||'Действие не выполнено.')};return response.json();
 }
 async function perform(path,body){showError('');try{await request(path,body);await refresh()}catch(e){showError(e.message)}}
 function reveal(section){if(currentView===section)return;for(const id of sections)el(id).hidden=id!==section;currentView=section;
  const activeStep = {preflight:0, choose:1, credentials:1, trust:1, install:2, ready:3}[section];
  document.querySelectorAll('.step').forEach((step, index) => {
   step.classList.toggle('active', index === activeStep);
   step.classList.toggle('done', index < activeStep);
   if (index === activeStep) step.setAttribute('aria-current', 'step');
   else step.removeAttribute('aria-current');
  });
  const heading=el(section).querySelector('h1');if(heading){heading.tabIndex=-1;heading.focus({preventScroll:true})}}
 async function profiles(){try{const list=await request('/api/profiles');const select=el('saved');select.replaceChildren();for(const p of list){const option=document.createElement('option');option.value=p.id;option.textContent=`${p.host} · ${p.project}`;select.append(option)}el('saved-area').hidden=list.length===0;profilesLoaded=true}catch{}}
 function clearSecrets(form){for(const node of form.querySelectorAll('input[type=password],textarea'))node.value=''}
 async function refresh(){
  if(stopped)return;
  try{
   const s=await request('/api/status');if(stopped)return;const busy=s.operation.busy; el('assets-error').hidden=s.assetsReady;
   el('cancel').hidden=!busy;el('progress').hidden=!busy;progress=busy?(phases[s.operation.phase]||'Выполняем действие…'):'';el('progress').textContent=translate(progress);
   for(const node of document.querySelectorAll('button, input, textarea, select')){if(node.id!=='quit' && node.id!=='cancel' && node!==language && !node.closest('dialog') && node.id!=='support')node.disabled=busy}
   el('confirm-trust').disabled=busy;el('trust-button').disabled=busy||!el('confirm-trust').checked;
   if(!busy && s.operation.phase==='checking' && !s.operation.error)checked=true;
   const error=s.state==='trust-required'?'':s.operation.error;if(error)showError(error);
   let view='choose';if(s.state==='ready')checked=true;if(!checked)view='preflight';else if(s.state==='trust-required')view='trust';else if(s.state==='ready')view='ready';else if(s.state==='connected')view='install';else if(s.needsCredentials)view='credentials';
   reveal(view);
   if(view==='trust'){el('fingerprint').textContent=s.fingerprint;el('changed').hidden=!s.changed}
   if(view==='ready'){
    renderRelease(s);
    if (openProtectedBrowser && !busy) {
     openProtectedBrowser=false;
     el('open-browser').click();
    }
    const mode=el('launch-mode');if(s.mode!=='both'){mode.value=s.mode;el('launch-mode-field').hidden=true}else el('launch-mode-field').hidden=false;
   }
   if(view==='choose'&&!profilesLoaded)await profiles();
   if(lastState!==s.state){lastState=s.state;if(s.state==='disconnected'){profilesLoaded=false;el('browser-area').hidden=true;el('browser').removeAttribute('src')}}
  }catch(e){showError('Приложение недоступно. Откройте Relay заново.');stopped=true}
 }
 async function start(){
  try{const token=location.hash.slice(1);history.replaceState(null,'',location.pathname);let session;
   if(token){const res=await fetch('/bootstrap',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token})});if(!res.ok)throw new Error('Не удалось открыть сеанс. Запустите приложение снова.');session=await res.json()}
   else session=await request('/session');csrf=session.csrf;await refresh();setInterval(refresh,1000);
  }catch(e){showError(e.message);reveal('preflight');el('check').disabled=true}
 }
 el('support').addEventListener('click', () => el('support-dialog').showModal());
 for (const close of document.querySelectorAll('[data-close]')) {
  close.addEventListener('click', () => close.closest('dialog').close());
 }
 el('check').addEventListener('click',()=>perform('/api/check',{}));
 el('pick').addEventListener('click',async()=>{try{const data=await request('/api/pick-project',{});el('project').value=data.project}catch(e){showError(e.message)}});
 el('mode').addEventListener('change',()=>{el('api-field').hidden=el('mode').value==='subscription'});
 el('connect-form').addEventListener('submit',async event=>{event.preventDefault();const body={host:el('host').value.trim(),user:el('user').value.trim(),port:Number(el('port').value),password:el('password').value,privateKey:el('private-key').value,passphrase:el('passphrase').value,sudoPassword:el('sudo').value,project:el('project').value,mode:el('mode').value,apiKey:el('api-key').value,memoryOnly:!el('memory').checked};await perform('/api/connect',body);clearSecrets(el('connect-form'))});
 el('restore-form').addEventListener('submit',async event=>{event.preventDefault();const body={password:el('restore-password').value,privateKey:el('restore-key').value,passphrase:el('restore-passphrase').value,sudoPassword:el('restore-sudo').value};await perform('/api/connect',body);clearSecrets(el('restore-form'))});
 el('reconnect').addEventListener('click',()=>perform('/api/reconnect',{id:el('saved').value}));
 el('confirm-trust').addEventListener('change',()=>{el('trust-button').disabled=!el('confirm-trust').checked});
 el('trust-button').addEventListener('click',()=>perform('/api/trust',{fingerprint:el('fingerprint').textContent}));
 el('install-button').addEventListener('click',()=>perform('/api/install',{}));
 el('launch-new').addEventListener('click',()=>perform('/api/launch',{action:'new',mode:el('launch-mode').value}));el('launch-resume').addEventListener('click',()=>perform('/api/launch',{action:'resume',mode:el('launch-mode').value}));
 el('open-browser').addEventListener('click',()=>{el('browser-area').hidden=false;el('browser').src='/browser/vnc.html?autoconnect=true&resize=scale&path=browser%2Fwebsockify'});
 el('save-memory').addEventListener('click',()=>perform('/api/save',{memoryOnly:true}));el('disconnect').addEventListener('click',()=>perform('/api/disconnect',{}));
 el('cancel').addEventListener('click',()=>perform('/api/cancel',{}));
 el('quit').addEventListener('click',async()=>{try{await request('/api/quit',{});stopped=true;finished=true;renderLanguage()}catch(e){showError(e.message)}});
 start();
})();
