// Проверка оценки качества раздачи (rateRelease): берёт блок из web/app.js и
// гоняет его на названиях, похожих на настоящие раздачи rutor/Кинозала.
const fs = require('fs');
const src = fs.readFileSync(__dirname + '/../web/app.js', 'utf8');
const m = src.match(/\/\* QUALITY-BEGIN \*\/([\s\S]*?)\/\* QUALITY-END \*\//);
if (!m) { console.error('блок QUALITY не найден'); process.exit(1); }
const { rateRelease, playVerdict, dubsOf, healthOf, liveHealth } = new Function(m[1] + '; return { rateRelease, rateTip, playVerdict, dubsOf, healthOf, liveHealth };')();
let fail = 0;
const ok = (c, msg) => { if (!c) { fail++; console.error('FAIL: ' + msg); } };
const r = (title, seed, gb) => rateRelease({ title, seed, size_bytes: gb ? gb * 1e9 : 0 });

const remux = r('Матрица / The Matrix (1999) BDRemux 2160p HDR Dolby Vision | Дубляж', 300, 60);
ok(remux.res === '4K' && remux.source === 'Remux' && remux.hdr && remux.ru && remux.audio === 'Дубляж', 'remux 4K: ' + JSON.stringify(remux));
const web = r('Фильм (2023) WEB-DL 1080p | MVO', 120, 4);
ok(web.res === '1080p' && web.source === 'WEB-DL' && web.audio === 'Многоголосый', 'web-dl: ' + JSON.stringify(web));
const cam = r('Фильм (2024) CAMRip 720p | Дубляж', 500, 1.5);
ok(cam.bad && cam.score <= 15, 'экранка должна быть внизу: ' + cam.score);
const orig = r('Movie (2022) BDRip 1080p x265 Original ENG + Subs', 50, 3);
ok(!orig.ru, 'без русской дорожки: ' + JSON.stringify(orig));
ok(remux.score > web.score && web.score > orig.score && orig.score > cam.score, 'порядок оценок: ' + [remux, web, orig, cam].map(x => x.score));
ok(r('Фильм 1080p WEB-DL Дубляж', 0, 4).score <= 30, 'без сидов потолок 30');
ok(r('Фильм 1080p WEB-DL Дубляж', 100, 0.3).notes.some(n => /мал/.test(n)), 'подозрительно малый размер');
const sd = r('Старый фильм DVDRip Лицензия', 20, 1.4);
ok(sd.res === 'SD' && sd.source === 'DVD' && sd.ru, 'dvdrip: ' + JSON.stringify(sd));
ok(rateRelease({}).score >= 0 && rateRelease(null).score >= 0, 'пустой ввод не падает');
const bad = playVerdict({ streams: [{ codec_type: 'video', codec_name: 'hevc' }, { codec_type: 'audio', codec_name: 'dts', tags: { language: 'rus' } }] });
ok(!bad.ok && bad.ru && bad.problems.length === 2 && /внешнем плеере/.test(bad.text), 'HEVC+DTS не играет: ' + JSON.stringify(bad));
const good = playVerdict({ streams: [{ codec_type: 'video', codec_name: 'h264' }, { codec_type: 'audio', codec_name: 'aac' }] });
ok(good.ok && !good.ru, 'H264+AAC играет: ' + JSON.stringify(good));
ok(playVerdict(null).ok, 'пустой ответ не падает');
// Озвучки: студия как слово, без ложных совпадений внутри других слов.
const hod = dubsOf('Дом дракона / House of the Dragon / Сезон: 2 / Серии: 1-8 из 8 [2024, WEB-DL 1080p] | LostFilm, HDRezka Studio');
ok(hod.includes('LostFilm') && hod.includes('HDrezka Studio') && hod.length === 2, 'две студии: ' + JSON.stringify(hod));
ok(dubsOf('Аниме [1-12 из 12] | AniDUB').join() === 'AniDUB', 'AniDUB не превращается в «Дубляж»: ' + JSON.stringify(dubsOf('Аниме | AniDUB')));
ok(dubsOf('Фильм (2020) WEB-DL 1080p | Дубляж').join() === 'Дубляж', 'дубляж словом');
ok(dubsOf('Ловушка (Triwinkle) 1080p').length === 0, 'wink внутри слова — не Wink: ' + JSON.stringify(dubsOf('Ловушка (Triwinkle) 1080p')));
ok(dubsOf('').length === 0 && dubsOf(null).length === 0, 'пустое название');
// Здоровье раздачи до запуска.
ok(healthOf({ title: 'Фильм 1080p', seed: 0, peer: 4 }).level === 'bad', 'без сидов — плохо');
ok(healthOf({ title: 'Фильм 1080p', seed: 2, size_bytes: 3e9 }).level === 'weak', 'два сида — слабо');
ok(healthOf({ title: 'Фильм 2160p Remux', seed: 4, size_bytes: 70e9 }).level === 'bad', 'огромная раздача на 4 сида');
ok(healthOf({ title: 'Сериал 1080p', seed: 4, size_bytes: 20e9 }).level === 'weak', '20 ГБ на 4 сида — слабо');
ok(healthOf({ title: 'Фильм 1080p WEB-DL', seed: 150, size_bytes: 4e9 }).level === 'ok', 'живая раздача — порядок');
ok(healthOf({ title: 'Фильм 1080p', seed: 300, size_bytes: 5e7 }).level === 'bad', 'подделка: 50 МБ «1080p»');
ok(healthOf({ title: 'Фильм CAMRip', seed: 300, size_bytes: 1.4e9 }).level === 'weak', 'экранка');
ok(healthOf({ title: 'Из библиотеки' }).level === '', 'сиды неизвестны — без оценки');
// Здоровье идущей раздачи.
ok(liveHealth({ age: 13000, seeds: 0, peers: 0 }).level === 'bad', 'нет пиров 13 с');
ok(liveHealth({ age: 5000, seeds: 0, peers: 0 }).level === 'ok', 'первые секунды — ещё рано судить');
ok(liveHealth({ age: 40000, stall: 25000, seeds: 3, peers: 3, sp: 0 }).level === 'bad', 'данные стоят 25 с');
ok(liveHealth({ age: 15000, seeds: 1, peers: 1, sp: 100 * 1024 }).level === 'weak', 'медленно с одного сида');
ok(liveHealth({ age: 30000, seeds: 40, peers: 25, sp: 8e6 }).level === 'ok', 'быстро — порядок');
ok(liveHealth(null).level === '', 'пустой ввод');
if (fail) process.exit(1);
console.log('quality: ok');
