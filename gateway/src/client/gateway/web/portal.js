'use strict';
const byId = id => document.getElementById(id);
for (let i = 0; i < 29; i++) {
    const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    const x = 26 + 8 * i;
    path.setAttribute('d', 'M' + x + ' -30 q-62 56 -2 96 t-22 87 t-35 104');
    byId('lines').append(path);
}

function bytes(value) {
    const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
    let i = 0;
    while (value >= 1024 && i < units.length - 1) { value /= 1024; i++; }
    return value.toLocaleString('ru', { maximumFractionDigits: 1 }) + ' ' + units[i];
}

let rendered = '';
function render(state) {
    byId('device').textContent = state.name;
    byId('address').textContent = state.address.split('/')[0];
    byId('mgmt').textContent = state.management ? 'Сеть подключена' : 'Нет связи с сервером управления';
    byId('mgmt').classList.toggle('connected', state.management);
    byId('rx').textContent = bytes(state.rx);
    byId('tx').textContent = bytes(state.tx);
    byId('dns').textContent = state.dns ? 'DNS включён' : 'DNS недоступен';
    const selected = state.exits.find(e => e.selected);
    byId('notice').textContent = !state.exits.length ? 'Нет назначенных выходов. Обратитесь к администратору.'
        : !selected ? 'Выберите выход, чтобы включить интернет в профиле Full.'
        : !selected.active ? 'Выход недоступен или подключается. Интернет в профиле Full заблокирован.' : '';
    const next = JSON.stringify(state.exits);
    if (rendered === next) return;
    rendered = next;
    const focused = document.activeElement?.dataset.exit;
    byId('exits').replaceChildren(...state.exits.map(exit => {
        const button = document.createElement('button');
        button.type = 'button';
        button.dataset.exit = exit.id;
        button.setAttribute('aria-pressed', String(exit.selected));
        button.disabled = exit.active || !exit.online;
        button.innerHTML = '<span class="radio"></span><span class="info"><strong></strong><small></small></span><span class="latency"></span>';
        button.querySelector('strong').textContent = exit.id;
        button.querySelector('small').textContent = !exit.online ? 'Недоступен' :
            (exit.active ? 'Активен · ' : '') + (exit.relayed ? 'Через реле' : 'Напрямую');
        button.querySelector('.latency').textContent = exit.online && exit.latencyMs ? exit.latencyMs + ' мс' : '—';
        button.onclick = () => refresh(exit.id);
        return button;
    }));
    if (focused) [...byId('exits').children].find(b => b.dataset.exit === focused)?.focus();
}

let busy = false;
let pending;
async function refresh(id) {
    if (busy) {
        // A tap during a slow status poll must still change the exit.
        if (id) pending = id;
        return;
    }
    busy = true;
    const request = new AbortController();
    const timer = setTimeout(() => request.abort(), 8000);
    try {
        if (id) byId('notice').textContent = 'Переключение…';
        const response = await fetch(id ? '/api/exit' : '/api/status', {
            method: id ? 'POST' : 'GET',
            headers: { 'Content-Type': 'application/json', 'X-NetBird-Portal': '1' },
            body: id ? JSON.stringify({ id }) : undefined,
            signal: request.signal
        });
        if (!response.ok) throw new Error();
        render(await response.json());
    } catch {
        byId('notice').textContent = id ? 'Не удалось переключить выход. Проверьте подключение.' : 'Нет связи со шлюзом. Проверьте подключение Amnezia.';
        byId('mgmt').textContent = 'Нет связи';
        byId('mgmt').classList.remove('connected');
    } finally {
        clearTimeout(timer);
        busy = false;
        if (pending) {
            const next = pending;
            pending = undefined;
            refresh(next);
        }
    }
}
refresh();
setInterval(() => { if (!document.hidden) refresh(); }, 4000);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
