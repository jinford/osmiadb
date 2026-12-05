#!/usr/bin/env python3
"""Generate README SVG diagrams under docs/assets/.

Run from the repository root:
    python3 docs/assets/generate.py
"""
from pathlib import Path
import html

OUT = Path(__file__).resolve().parent

FONT_SANS = "system-ui, -apple-system, 'Segoe UI', Roboto, 'Hiragino Sans', 'Noto Sans JP', sans-serif"
FONT_MONO = "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace"

# Single dark-card palette tuned to look crisp on both GitHub Light (#ffffff)
# and GitHub Dark (#0d1117) backgrounds.
PALETTE = {
    "bg": "#11161f",
    "bg_border": "#2b3545",
    "panel_bg": "#161d29",
    "panel_border": "#303b4e",
    "card_bg": "#1d2636",
    "card_border": "#39465c",
    "card_sub_bg": "#161d29",
    "osmia_panel_bg": "#171d28",
    "osmia_panel_border": "#c2670a",
    "osmia_bin_bg": "#1d2432",
    "osmia_bin_border": "#e0820b",
    "osmia_card_bg": "#232c3d",
    "osmia_card_border": "#425068",
    "text": "#f0f6fc",
    "muted": "#9aa4b2",
    "amber": "#f59e0b",
    "amber_text": "#fbbf24",
    "blue": "#38bdf8",
    "blue_soft": "#0e263b",
    "blue_text": "#7dd3fc",
    "line": "#7b8696",
    "env_bg": "#131924",
    "env_border": "#3f4b5f",
}

STACK_TEXT = {
    "en": {
        "before_title": "Typical backend stack",
        "app": "App & Workers",
        "oltp": "OLTP DB + Outbox",
        "cdc": "Relay / CDC",
        "mq": "Queue + DLQ",
        "cron": "Cron / Scheduler",
        "an": "Analytics DB",
        "an_sub": "dashboards & logs",
        "sync": "sync",
        "after_title": "With OsmiaDB",
        "app_sdk": "Official SDK (osmiadb)",
        "wire_top": "gRPC / HTTP+JSON",
        "wire_bot": "1 atomic transaction",
        "bin_title": "osmia — single binary",
        "c1_t": "Tables & Indexes",
        "c1_s": "TENANT BY · REF · TTL",
        "c2_t": "Streams, Timers & Schedules",
        "c2_s": "EMIT · ACK · DLQ · cron",
        "c3_t": "Append-Only Columnar",
        "c3_s": "History & in-app dashboards",
        "c4_t": "CLI, Migrations & S3 Backups",
        "c4_s": "osmia migrate · restore",
    },
    "ja": {
        "before_title": "一般的なバックエンドの構成",
        "app": "アプリ & ワーカー",
        "oltp": "OLTP DB + Outbox",
        "cdc": "リレー / CDC",
        "mq": "キュー + DLQ",
        "cron": "Cron / スケジューラ",
        "an": "分析用 DB",
        "an_sub": "ダッシュボード・履歴",
        "sync": "同期",
        "after_title": "OsmiaDB を使った構成",
        "app_sdk": "公式 SDK (osmiadb)",
        "wire_top": "gRPC / HTTP+JSON",
        "wire_bot": "1 つの原子的トランザクション",
        "bin_title": "osmia — 単一バイナリ",
        "c1_t": "テーブル & 索引",
        "c1_s": "TENANT BY · REF · TTL",
        "c2_t": "Stream・タイマー・Schedule",
        "c2_s": "EMIT · ACK · DLQ · cron",
        "c3_t": "Append-Only 列指向",
        "c3_s": "履歴・アプリ内ダッシュボード",
        "c4_t": "CLI・マイグレーション・S3 バックアップ",
        "c4_s": "osmia migrate · restore",
    },
}

LAYERS_TEXT = {
    "en": {
        "title": "OsmiaDB Layered Architecture & Data Flow",
        "leg_w": "Write path",
        "leg_r": "Snapshot read path",
        "client": "Client (gRPC / HTTP+JSON)",
        "lbl_w": "Write",
        "lbl_r": "Read",
        "l1_t": "API / Router",
        "l1_s": "Authentication, request validation & transparent shard routing",
        "l2_t": "Query Processor",
        "l2_s": "Stateless SQL parsing, planning & execution against a consistent Snapshot",
        "e_cr": "commit request (read ranges + candidate writes)",
        "l3_t": "Adjudicator",
        "l3_s": "Conflict check, commit order, timestamps & IDs (leader memory only)",
        "e_ce": "committed entries (exact values)",
        "l4_t": "Journal",
        "l4_s": "Persists & replicates entries in LSN order (WAL / Raft)",
        "e_ap": "apply in LSN order",
        "snap_1": "Snapshot reads",
        "snap_2": "bypass Adjudicator",
        "snap_3": "& Journal",
        "l5_t": "Storage",
        "l5_s": "Deterministic State Machine (no SQL re-execution) + consistent Snapshots",
        "s1_t": "KV Store",
        "s1_s": "Tables · Indexes · Catalog",
        "s2_t": "Columnar Store",
        "s2_s": "Append-Only · .cpart",
        "s3_t": "Stream Store",
        "s3_s": "Events · Delivery state",
        "env_t": "Environment",
        "env_s": "Disk · Clock · Network · Object Storage · Randomness — isolated at the bottom (one-way top-down dependencies)",
    },
    "ja": {
        "title": "OsmiaDB のレイヤー構成と保存・読み出しの流れ",
        "leg_w": "保存（書き込み）",
        "leg_r": "読み出し（Snapshot）",
        "client": "Client (gRPC / HTTP+JSON)",
        "lbl_w": "書き込み",
        "lbl_r": "読み出し",
        "l1_t": "API / Router",
        "l1_s": "リクエスト受付・認証・担当シャードへの透過転送",
        "l2_t": "Query Processor",
        "l2_s": "SQL を解析・計画・実行し、Snapshot を読んで書き込み候補を作る（状態を持たない）",
        "e_cr": "commit request（読んだ範囲 + 書き込み候補）",
        "l3_t": "Adjudicator",
        "l3_s": "競合を判定し、コミット順・時刻・ID を確定する（リーダーのメモリのみ）",
        "e_ce": "確定エントリ（絶対値）",
        "l4_t": "Journal",
        "l4_s": "確定した変更を LSN 順に永続化・複製する（WAL / Raft）",
        "e_ap": "LSN 順に適用",
        "snap_1": "Snapshot 読み出し",
        "snap_2": "Adjudicator・Journal",
        "snap_3": "は通らない",
        "l5_t": "Storage",
        "l5_s": "SQL を再実行せず決定論的に状態を反映する State Machine と Snapshot 読み口",
        "s1_t": "KV Store",
        "s1_s": "Table・索引・カタログ",
        "s2_t": "Columnar Store",
        "s2_s": "Append-Only・.cpart",
        "s3_t": "Stream Store",
        "s3_s": "イベント・配信状態",
        "env_t": "Environment",
        "env_s": "ディスク・時計・ネットワーク・オブジェクトストレージ・乱数を最下層に隔離（依存は上から下への一方向のみ）",
    },
}


def e(s: str) -> str:
    return html.escape(s, quote=True)


def gen_stack_svg(lang: str) -> str:
    c = PALETTE
    t = STACK_TEXT[lang]
    w, h = 880, 460
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" role="img" aria-label="{e(t['before_title'])} vs {e(t['after_title'])}">
  <defs>
    <marker id="arr-gray" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 1 1.5 L 9 5 L 1 8.5 z" fill="{c['line']}"/>
    </marker>
    <marker id="arr-amber" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 1 1.5 L 9 5 L 1 8.5 z" fill="{c['amber']}"/>
    </marker>
  </defs>
  <style>
    text {{ font-family: {FONT_SANS}; }}
    .mono {{ font-family: {FONT_MONO}; }}
  </style>

  <!-- Canvas -->
  <rect x="0.75" y="0.75" width="{w - 1.5}" height="{h - 1.5}" rx="12" fill="{c['bg']}" stroke="{c['bg_border']}" stroke-width="1.5"/>

  <!-- BEFORE PANEL -->
  <rect x="16" y="16" width="848" height="192" rx="10" fill="{c['panel_bg']}" stroke="{c['panel_border']}" stroke-width="1.2" stroke-dasharray="5 4"/>
  <text x="34" y="42" fill="{c['muted']}" font-size="13" font-weight="700">{e(t['before_title'])}</text>

  <!-- Before nodes -->
  <rect x="34" y="88" width="142" height="58" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="105" y="122" text-anchor="middle" fill="{c['text']}" font-size="13" font-weight="600">{e(t['app'])}</text>

  <rect x="234" y="64" width="156" height="48" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="312" y="93" text-anchor="middle" fill="{c['text']}" font-size="12.5" font-weight="600">{e(t['oltp'])}</text>

  <rect x="444" y="64" width="132" height="48" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="510" y="93" text-anchor="middle" fill="{c['text']}" font-size="12.5" font-weight="600">{e(t['cdc'])}</text>

  <rect x="630" y="64" width="148" height="48" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="704" y="93" text-anchor="middle" fill="{c['text']}" font-size="12.5" font-weight="600">{e(t['mq'])}</text>

  <rect x="234" y="142" width="156" height="48" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="312" y="171" text-anchor="middle" fill="{c['text']}" font-size="12.5" font-weight="600">{e(t['cron'])}</text>

  <rect x="444" y="142" width="186" height="48" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="537" y="163" text-anchor="middle" fill="{c['text']}" font-size="12.5" font-weight="600">{e(t['an'])}</text>
  <text x="537" y="180" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['an_sub'])}</text>

  <!-- Before arrows -->
  <path d="M 176 105 L 204 105 L 204 88 L 230 88" fill="none" stroke="{c['line']}" stroke-width="1.5" marker-end="url(#arr-gray)"/>
  <line x1="390" y1="88" x2="440" y2="88" stroke="{c['line']}" stroke-width="1.5" marker-end="url(#arr-gray)"/>
  <line x1="576" y1="88" x2="626" y2="88" stroke="{c['line']}" stroke-width="1.5" marker-end="url(#arr-gray)"/>
  <path d="M 778 88 L 814 88 L 814 198 L 105 198 L 105 150" fill="none" stroke="{c['line']}" stroke-width="1.4" marker-end="url(#arr-gray)"/>
  <path d="M 234 166 L 204 166 L 204 130 L 180 130" fill="none" stroke="{c['line']}" stroke-width="1.5" marker-end="url(#arr-gray)"/>
  <path d="M 390 100 L 414 100 L 414 166 L 440 166" fill="none" stroke="{c['line']}" stroke-width="1.4" stroke-dasharray="4 3" marker-end="url(#arr-gray)"/>
  <rect x="396" y="124" width="36" height="16" rx="4" fill="{c['panel_bg']}"/>
  <text x="414" y="136" text-anchor="middle" fill="{c['muted']}" font-size="10.5" font-style="italic">{e(t['sync'])}</text>

  <!-- Transition arrow -->
  <line x1="440" y1="212" x2="440" y2="234" stroke="{c['amber']}" stroke-width="2.2" marker-end="url(#arr-amber)"/>

  <!-- AFTER PANEL -->
  <rect x="16" y="242" width="848" height="202" rx="10" fill="{c['osmia_panel_bg']}" stroke="{c['osmia_panel_border']}" stroke-width="1.6"/>
  <text x="34" y="268" fill="{c['amber_text']}" font-size="13.5" font-weight="700">{e(t['after_title'])}</text>

  <rect x="34" y="318" width="168" height="68" rx="8" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.4"/>
  <text x="118" y="346" text-anchor="middle" fill="{c['text']}" font-size="13.5" font-weight="700">{e(t['app'])}</text>
  <text x="118" y="368" text-anchor="middle" fill="{c['muted']}" font-size="11">{e(t['app_sdk'])}</text>

  <line x1="208" y1="352" x2="354" y2="352" stroke="{c['amber']}" stroke-width="2" marker-start="url(#arr-amber)" marker-end="url(#arr-amber)"/>
  <text x="281" y="338" text-anchor="middle" fill="{c['text']}" font-size="11.5" font-weight="600" class="mono">{e(t['wire_top'])}</text>
  <text x="281" y="372" text-anchor="middle" fill="{c['amber_text']}" font-size="10.5" font-weight="600">{e(t['wire_bot'])}</text>

  <!-- Single binary container -->
  <rect x="362" y="284" width="486" height="146" rx="10" fill="{c['osmia_bin_bg']}" stroke="{c['osmia_bin_border']}" stroke-width="1.6"/>
  <text x="380" y="306" fill="{c['amber_text']}" font-size="12.5" font-weight="700" class="mono">{e(t['bin_title'])}</text>

  <rect x="376" y="316" width="224" height="48" rx="7" fill="{c['osmia_card_bg']}" stroke="{c['osmia_card_border']}" stroke-width="1.2"/>
  <text x="488" y="337" text-anchor="middle" fill="{c['text']}" font-size="12" font-weight="600">{e(t['c1_t'])}</text>
  <text x="488" y="354" text-anchor="middle" fill="{c['muted']}" font-size="10.5" class="mono">{e(t['c1_s'])}</text>

  <rect x="610" y="316" width="224" height="48" rx="7" fill="{c['osmia_card_bg']}" stroke="{c['osmia_card_border']}" stroke-width="1.2"/>
  <text x="722" y="337" text-anchor="middle" fill="{c['text']}" font-size="12" font-weight="600">{e(t['c2_t'])}</text>
  <text x="722" y="354" text-anchor="middle" fill="{c['muted']}" font-size="10.5" class="mono">{e(t['c2_s'])}</text>

  <rect x="376" y="372" width="224" height="48" rx="7" fill="{c['osmia_card_bg']}" stroke="{c['osmia_card_border']}" stroke-width="1.2"/>
  <text x="488" y="393" text-anchor="middle" fill="{c['text']}" font-size="12" font-weight="600">{e(t['c3_t'])}</text>
  <text x="488" y="410" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['c3_s'])}</text>

  <rect x="610" y="372" width="224" height="48" rx="7" fill="{c['osmia_card_bg']}" stroke="{c['osmia_card_border']}" stroke-width="1.2"/>
  <text x="722" y="393" text-anchor="middle" fill="{c['text']}" font-size="11.2" font-weight="600">{e(t['c4_t'])}</text>
  <text x="722" y="410" text-anchor="middle" fill="{c['muted']}" font-size="10.5" class="mono">{e(t['c4_s'])}</text>
</svg>
'''


def gen_layers_svg(lang: str) -> str:
    c = PALETTE
    t = LAYERS_TEXT[lang]
    w, h = 880, 620
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" role="img" aria-label="{e(t['title'])}">
  <defs>
    <marker id="arr-amber" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 1 1.5 L 9 5 L 1 8.5 z" fill="{c['amber']}"/>
    </marker>
    <marker id="arr-blue" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 1 1.5 L 9 5 L 1 8.5 z" fill="{c['blue']}"/>
    </marker>
  </defs>
  <style>
    text {{ font-family: {FONT_SANS}; }}
    .mono {{ font-family: {FONT_MONO}; }}
  </style>

  <!-- Canvas -->
  <rect x="0.75" y="0.75" width="{w - 1.5}" height="{h - 1.5}" rx="12" fill="{c['bg']}" stroke="{c['bg_border']}" stroke-width="1.5"/>

  <!-- Header & Legend -->
  <text x="24" y="35" fill="{c['muted']}" font-size="13.5" font-weight="700">{e(t['title'])}</text>
  <line x1="590" y1="31" x2="614" y2="31" stroke="{c['amber']}" stroke-width="2.5"/>
  <text x="622" y="35" fill="{c['muted']}" font-size="11.5" font-weight="500">{e(t['leg_w'])}</text>
  <line x1="734" y1="31" x2="758" y2="31" stroke="{c['blue']}" stroke-width="2.5"/>
  <text x="766" y="35" fill="{c['muted']}" font-size="11.5" font-weight="500">{e(t['leg_r'])}</text>

  <!-- Client pill -->
  <rect x="290" y="52" width="300" height="36" rx="18" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.4"/>
  <text x="440" y="75" text-anchor="middle" fill="{c['text']}" font-size="13" font-weight="700">{e(t['client'])}</text>

  <!-- Client -> API / Router -->
  <line x1="370" y1="88" x2="370" y2="112" stroke="{c['amber']}" stroke-width="2" marker-end="url(#arr-amber)"/>
  <text x="358" y="105" text-anchor="end" fill="{c['amber_text']}" font-size="11" font-weight="600">{e(t['lbl_w'])}</text>
  <line x1="510" y1="88" x2="510" y2="112" stroke="{c['blue']}" stroke-width="2" marker-end="url(#arr-blue)"/>
  <text x="522" y="105" text-anchor="start" fill="{c['blue_text']}" font-size="11" font-weight="600">{e(t['lbl_r'])}</text>

  <!-- API / Router -->
  <rect x="24" y="116" width="832" height="54" rx="9" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="44" y="139" fill="{c['text']}" font-size="13.5" font-weight="700">{e(t['l1_t'])}</text>
  <text x="44" y="158" fill="{c['muted']}" font-size="11.5">{e(t['l1_s'])}</text>

  <!-- API / Router -> Query Processor -->
  <line x1="370" y1="170" x2="370" y2="192" stroke="{c['amber']}" stroke-width="2" marker-end="url(#arr-amber)"/>
  <line x1="510" y1="170" x2="510" y2="192" stroke="{c['blue']}" stroke-width="2" marker-end="url(#arr-blue)"/>

  <!-- Query Processor -->
  <rect x="24" y="196" width="832" height="54" rx="9" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="44" y="219" fill="{c['text']}" font-size="13.5" font-weight="700">{e(t['l2_t'])}</text>
  <text x="44" y="238" fill="{c['muted']}" font-size="11.5">{e(t['l2_s'])}</text>

  <!-- Query Processor -> Adjudicator -->
  <line x1="312" y1="250" x2="312" y2="278" stroke="{c['amber']}" stroke-width="2" marker-end="url(#arr-amber)"/>
  <text x="324" y="268" fill="{c['amber_text']}" font-size="11" font-weight="600">{e(t['e_cr'])}</text>

  <!-- Adjudicator -->
  <rect x="24" y="282" width="584" height="56" rx="9" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="44" y="305" fill="{c['text']}" font-size="13.5" font-weight="700">{e(t['l3_t'])}</text>
  <text x="44" y="325" fill="{c['muted']}" font-size="11.5">{e(t['l3_s'])}</text>

  <!-- Adjudicator -> Journal -->
  <line x1="312" y1="338" x2="312" y2="366" stroke="{c['amber']}" stroke-width="2" marker-end="url(#arr-amber)"/>
  <text x="324" y="356" fill="{c['amber_text']}" font-size="11" font-weight="600">{e(t['e_ce'])}</text>

  <!-- Journal -->
  <rect x="24" y="370" width="584" height="56" rx="9" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="44" y="393" fill="{c['text']}" font-size="13.5" font-weight="700">{e(t['l4_t'])}</text>
  <text x="44" y="413" fill="{c['muted']}" font-size="11.5">{e(t['l4_s'])}</text>

  <!-- Journal -> Storage -->
  <line x1="312" y1="426" x2="312" y2="454" stroke="{c['amber']}" stroke-width="2" marker-end="url(#arr-amber)"/>
  <text x="324" y="444" fill="{c['amber_text']}" font-size="11" font-weight="600">{e(t['e_ap'])}</text>

  <!-- Snapshot Read Bypass -->
  <line x1="678" y1="256" x2="678" y2="452" stroke="{c['blue']}" stroke-width="2.2" marker-start="url(#arr-blue)" marker-end="url(#arr-blue)"/>
  <rect x="694" y="318" width="154" height="72" rx="8" fill="{c['blue_soft']}" stroke="{c['blue']}" stroke-width="1"/>
  <text x="771" y="340" text-anchor="middle" fill="{c['blue_text']}" font-size="12" font-weight="700">{e(t['snap_1'])}</text>
  <text x="771" y="359" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['snap_2'])}</text>
  <text x="771" y="375" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['snap_3'])}</text>

  <!-- Storage -->
  <rect x="24" y="458" width="832" height="90" rx="9" fill="{c['card_bg']}" stroke="{c['card_border']}" stroke-width="1.3"/>
  <text x="44" y="480" fill="{c['text']}" font-size="13.5" font-weight="700">{e(t['l5_t'])}</text>
  <text x="122" y="480" fill="{c['muted']}" font-size="11.5">{e(t['l5_s'])}</text>

  <rect x="44" y="492" width="252" height="44" rx="7" fill="{c['card_sub_bg']}" stroke="{c['card_border']}" stroke-width="1.1"/>
  <text x="170" y="511" text-anchor="middle" fill="{c['text']}" font-size="12" font-weight="700">{e(t['s1_t'])}</text>
  <text x="170" y="527" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['s1_s'])}</text>

  <rect x="314" y="492" width="252" height="44" rx="7" fill="{c['card_sub_bg']}" stroke="{c['card_border']}" stroke-width="1.1"/>
  <text x="440" y="511" text-anchor="middle" fill="{c['text']}" font-size="12" font-weight="700">{e(t['s2_t'])}</text>
  <text x="440" y="527" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['s2_s'])}</text>

  <rect x="584" y="492" width="252" height="44" rx="7" fill="{c['card_sub_bg']}" stroke="{c['card_border']}" stroke-width="1.1"/>
  <text x="710" y="511" text-anchor="middle" fill="{c['text']}" font-size="12" font-weight="700">{e(t['s3_t'])}</text>
  <text x="710" y="527" text-anchor="middle" fill="{c['muted']}" font-size="10.5">{e(t['s3_s'])}</text>

  <!-- Environment -->
  <rect x="24" y="562" width="832" height="44" rx="9" fill="{c['env_bg']}" stroke="{c['env_border']}" stroke-width="1.3" stroke-dasharray="5 4"/>
  <text x="44" y="588" fill="{c['text']}" font-size="12.5" font-weight="700">{e(t['env_t'])}</text>
  <text x="148" y="588" fill="{c['muted']}" font-size="11">{e(t['env_s'])}</text>
</svg>
'''


def main() -> None:
    for lang in ("en", "ja"):
        (OUT / f"stack-{lang}.svg").write_text(gen_stack_svg(lang), encoding="utf-8")
        (OUT / f"layers-{lang}.svg").write_text(gen_layers_svg(lang), encoding="utf-8")


if __name__ == "__main__":
    main()
