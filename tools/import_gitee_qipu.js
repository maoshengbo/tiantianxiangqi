// 把 Gitee 棋谱（wu99lin/chinese-chess，qipu/books/*.json）转换成 ChessMaster 的开局库。
//
// 源数据每局含：
//   t 标题, f 起始 FEN, m 着法数组（4 位数字坐标 xyxy）
//   c 逐着评注, n 说明
//
// 源坐标：x 0..8 左到右，y 0..9 上到下（黑在上 y=0，红在下 y=9）。
// 本项目坐标：x 0..8 左到右，y 0..9 红在下 y=0，黑在上 y=9。
// 因此 y 取反：本项目 y = 9 - 源 y，x 不变。
// UCI 走法 = ('a'+x1) + (9-y1) + ('a'+x2) + (9-y2)
//
// 用法：
//   node tools/import_gitee_qipu.js --dry-run   # 只统计，不写文件
//   node tools/import_gitee_qipu.js             # 合并进 book.json（自动备份）
const fs = require('fs');
const path = require('path');

const PROJECT = path.resolve(__dirname, '..');
const BOOKS_DIR = path.join(PROJECT, 'qipu', 'books');
const BOOK_FILE = path.join(PROJECT, 'book.json');
const BACKUP_FILE = path.join(PROJECT, 'book_before_gitee.json');

const STD_FEN_PREFIX = 'rnbakabnr/9/1c5c1/p1p1p1p1p/9/9/P1P1P1P1P/1C5C1/9/RNBAKABNR w';
const MAX_PLY = 30;
const TOP_N = 6;
const SOURCE = 'gitee.com/wu99lin/chinese-chess';

const dryRun = process.argv.includes('--dry-run');

function decodeMove(s) {
  if (typeof s !== 'string' || !/^\d{4}$/.test(s)) return null;
  const fx = +s[0], fy = +s[1], tx = +s[2], ty = +s[3];
  if (fx > 8 || tx > 8 || fy > 9 || ty > 9) return null;
  return String.fromCharCode(97 + fx) + (9 - fy) + String.fromCharCode(97 + tx) + (9 - ty);
}

function now() {
  const d = new Date();
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

let totalGames = 0, usableGames = 0, skippedFen = 0, skippedMove = 0;
const freq = new Map(); // prefix(key) -> Map<uci, count>

const files = fs.readdirSync(BOOKS_DIR).filter((f) => f.toLowerCase().endsWith('.json'));
for (const file of files) {
  let data;
  try {
    data = JSON.parse(fs.readFileSync(path.join(BOOKS_DIR, file), 'utf8'));
  } catch (e) {
    console.warn(`跳过无法解析的文件 ${file}: ${e.message}`);
    continue;
  }
  for (const g of data.games || []) {
    totalGames++;
    const fen = (g.f || '').trim();
    if (!fen.startsWith(STD_FEN_PREFIX)) {
      skippedFen++;
      continue;
    }
    const raw = g.m || [];
    const uciMoves = [];
    let bad = false;
    for (const m of raw) {
      const u = decodeMove(m);
      if (!u) { bad = true; break; }
      uciMoves.push(u);
    }
    if (bad) { skippedMove++; continue; }
    usableGames++;

    const prefix = [];
    const limit = Math.min(uciMoves.length, MAX_PLY);
    for (let i = 0; i < limit; i++) {
      const key = prefix.join(' ');
      let m = freq.get(key);
      if (!m) { m = new Map(); freq.set(key, m); }
      const u = uciMoves[i];
      m.set(u, (m.get(u) || 0) + 1);
      prefix.push(u);
    }
  }
}

const lines = {};
for (const [key, m] of freq) {
  const cands = [...m.entries()]
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .slice(0, TOP_N)
    .map((e) => e[0]);
  lines[key] = cands;
}

const positions = Object.keys(lines).length;
console.log(`棋谱文件: ${files.length}`);
console.log(`总棋局数: ${totalGames}`);
console.log(`可用棋局(标准开局): ${usableGames}`);
console.log(`跳过(非标准FEN/残局): ${skippedFen}`);
console.log(`跳过(着法格式异常): ${skippedMove}`);
console.log(`生成局面数(<=${MAX_PLY}步): ${positions}`);

if (dryRun) {
  console.log('\n--- 开局若干条示例 ---');
  for (const k of ['', freq.keys().next().value]) {
    if (k === undefined) continue;
    console.log(JSON.stringify(k), '=>', lines[k]);
  }
  console.log('\n[dry-run] 未写入任何文件');
  process.exit(0);
}

// 与已有开局库合并：引擎预计算着法保留在棋谱候选之后
let existing = { meta: {}, lines: {} };
if (fs.existsSync(BOOK_FILE)) {
  existing = JSON.parse(fs.readFileSync(BOOK_FILE, 'utf8'));
  fs.copyFileSync(BOOK_FILE, BACKUP_FILE);
  console.log(`原库已备份至 ${path.basename(BACKUP_FILE)} (${existing.lines ? Object.keys(existing.lines).length : 0} 个局面)`);
}
for (const [key, moves] of Object.entries(existing.lines || {})) {
  const arr = lines[key] ? lines[key].slice() : [];
  const seen = new Set(arr);
  for (const mv of moves || []) {
    if (!seen.has(mv)) { seen.add(mv); arr.push(mv); }
  }
  lines[key] = arr.slice(0, TOP_N);
}

const book = {
  meta: {
    generated: now(),
    movetime: existing.meta && existing.meta.movetime ? existing.meta.movetime : 0,
    pv: TOP_N,
    maxPly: MAX_PLY,
    source: SOURCE,
    games: usableGames,
  },
  lines,
};

fs.writeFileSync(BOOK_FILE, JSON.stringify(book, null, 2), 'utf8');
const finalSize = fs.statSync(BOOK_FILE).size;
console.log(`\n已写入 ${path.basename(BOOK_FILE)}: ${Object.keys(lines).length} 个局面, ${(finalSize / 1024 / 1024).toFixed(2)} MB`);
console.log(`来源: ${SOURCE} (${usableGames} 局标准开局棋谱)`);
