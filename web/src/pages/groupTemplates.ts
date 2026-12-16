import type { Node, Rule } from "../api";
import { acl4ssr, bm7 } from "./rulePresets";
import { acl4ssrFiles } from "./acl4ssrFiles";
import { uid, type EditableGroup, type EditableProfile, type EditableRule } from "./ProfileEditor";
import { tr } from "../i18n";

const QURE = "https://raw.githubusercontent.com/Koolson/Qure/master/IconSet/Color/";
const LOBE = "https://cdn.jsdelivr.net/npm/@lobehub/icons-static-png@1.97.1/light/";

/** A service group that can be added in one click, with the rules that route to it. */
export interface GroupTemplate {
  name: string;
  icon: string;
  /** Rule sets routed to the group: ACL4SSR lists when it has them, blackmatrix7 otherwise. */
  ruleSets?: string[];
  /**
   * Extra rules in Surge syntax without the policy ("TYPE,VALUE[,no-resolve]"), for what the
   * rule sets miss. "# …" lines become the comment of the next rule. Existing rules with the
   * same type and value are left alone.
   */
  rules?: string;
  /**
   * Region codes (e.g. "US") the service needs: only the country groups that collect those
   * regions are offered. Falls back to all country groups when the profile has none of them.
   */
  regions?: string[];
  /** Offer DIRECT first (services that usually work without a proxy). */
  direct?: boolean;
  /**
   * Desktop app process rules ("PROCESS-NAME,VALUE" lines, same syntax as rules), put at the very
   * top of the rules; existing ones with the same value are pointed at the group. Mobile configs drop them.
   */
  process?: string;
}

const proc = (...paths: string[]) => paths.map((p) => `PROCESS-NAME,${p}`).join("\n");

const claudeRules = `
# Claude 主域名（anthropic.com、claude.ai 已在 Claude 规则集里）
DOMAIN-SUFFIX,claude.com
DOMAIN-SUFFIX,clau.de
DOMAIN-SUFFIX,claude.app
DOMAIN-SUFFIX,claude.dev
DOMAIN-SUFFIX,claude.site
DOMAIN-SUFFIX,claude.new
DOMAIN-SUFFIX,claudeusercontent.com
DOMAIN-SUFFIX,claudemcpclient.com
DOMAIN-SUFFIX,claudemcpcontent.com
DOMAIN-SUFFIX,claudeacademy.com
DOMAIN-SUFFIX,claudepages.dev
DOMAIN-SUFFIX,claudestudio.com
DOMAIN-SUFFIX,chatbotclaude.com
DOMAIN-SUFFIX,ant.dev
DOMAIN-SUFFIX,antspace.dev
DOMAIN-SUFFIX,anthropic.team
# CDN 和静态资源
DOMAIN-SUFFIX,servd-anthropic-website.b-cdn.net
DOMAIN-SUFFIX,anthropic.com.cdn.cloudflare.net
# 认证 / 内容
DOMAIN-SUFFIX,anthropic.auth0.com
DOMAIN-SUFFIX,anthropic-com.ghost.io
# 监控和遥测
DOMAIN-SUFFIX,sentry.io
DOMAIN-SUFFIX,statsigapi.net
DOMAIN-SUFFIX,r.stripe.com
DOMAIN-SUFFIX,fcmtoken.googleapis.com
DOMAIN-KEYWORD,datadog
DOMAIN-KEYWORD,sift
# 客服 / 第三方 widget
DOMAIN-SUFFIX,intercom.io
DOMAIN-SUFFIX,intercomcdn.com
DOMAIN-SUFFIX,intercomassets.com
DOMAIN-SUFFIX,intercom-messenger.com
DOMAIN-SUFFIX,cdn.usefathom.com
# 人机验证 / KYC
DOMAIN-SUFFIX,hcaptcha.com
DOMAIN-SUFFIX,challenges.cloudflare.com
DOMAIN-SUFFIX,withpersona.com
DOMAIN-SUFFIX,yoti.com
# IP 段 / ASN 兜底
IP-CIDR,160.79.104.0/21,no-resolve
IP-CIDR,34.8.0.0/16,no-resolve
IP-CIDR,153.61.208.0/20,no-resolve
IP-CIDR,153.61.224.0/22,no-resolve
IP-CIDR6,2607:6bc0::/32,no-resolve
IP-ASN,399358,no-resolve
`;

// Turkish game top-up store; no public rule set covers it. Hosts seen on the site:
// www / cdn / cdn-eu / assets / livechat / node2 under oyunfor.com, product images on xmlbankasi.
const oyunforRules = `
# Oyunfor 主站、CDN、在线客服
DOMAIN-SUFFIX,oyunfor.com
# 商品图片 CDN
DOMAIN-SUFFIX,xmlbankasi.com
`;

// Meta's Muse agent (muse.ai). Hosts from the site's CSP: the app and its API / chat sockets
// on muse.ai and meta.ai, user content CDNs, Meta sign-in and the agent tool sandboxes.
// Facebook / fbcdn hosts it also loads are left to other rules.
const museRules = `
# Muse 主站和下载链接（applink.muse.ai）
DOMAIN-SUFFIX,muse.ai
# Meta AI 接口、聊天长连接（gateway / edge-chat / agent.meta.ai）
DOMAIN-SUFFIX,meta.ai
# 用户内容 CDN
DOMAIN-SUFFIX,metaaiusercontent.com
DOMAIN-SUFFIX,ecto1usercontent.com
# Meta 账号登录
DOMAIN-SUFFIX,auth.meta.com
# 智能体自建工具的沙箱页面
DOMAIN-SUFFIX,meta-agents-apps.workers.dev
`;

/** Parses a template's extra rules, routed to `policy`. */
function extraRules(text: string | undefined, policy: string): EditableRule[] {
  const out: EditableRule[] = [];
  let note: string[] = [];
  for (const raw of (text ?? "").split("\n")) {
    const t = raw.trim();
    if (!t) continue;
    if (t.startsWith("#")) { note.push(t.slice(1).trim()); continue; }
    const [type, value, ...opts] = t.split(",").map((x) => x.trim());
    out.push({ type, value, policy, noResolve: opts.includes("no-resolve") || undefined, includeChildren: (type === "PROCESS-NAME" && opts.includes("include-children")) || undefined, comment: note.join("\n") || undefined, _uid: uid() });
    note = [];
  }
  return out;
}

export const groupTemplates: { category: string; items: GroupTemplate[] }[] = [
  {
    category: tr("AI 服务"),
    items: [
      { name: "OpenAI", icon: QURE + "ChatGPT.png", ruleSets: ["OpenAi"], process: proc("/Applications/ChatGPT.app", "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT") },
      // ACL4SSR's Claude.list only has anthropic.com and claude.ai.
      { name: "Claude", icon: LOBE + "claude-color.png", ruleSets: ["Claude"], rules: claudeRules, process: proc("/Applications/Claude.app/", "/Applications/Claude.app/Contents/MacOS/Claude") },
      { name: "Gemini", icon: LOBE + "gemini-color.png", ruleSets: ["Gemini"], process: proc("/Applications/Gemini.app", "/Applications/Gemini.app/Contents/MacOS/Gemini") },
      { name: "Grok", icon: LOBE + "grok.png", rules: "DOMAIN-SUFFIX,grok.com\nDOMAIN-SUFFIX,x.ai" },
      { name: "Muse", icon: LOBE + "meta-color.png", rules: museRules, regions: ["US"] },
      { name: "Copilot", icon: QURE + "Microsoft.png", ruleSets: ["Copilot"] },
    ],
  },
  {
    category: tr("流媒体"),
    items: [
      { name: "Netflix", icon: QURE + "Netflix.png", ruleSets: ["Netflix"] },
      { name: "Disney+", icon: QURE + "Disney+.png", ruleSets: ["DisneyPlus"] },
      { name: "YouTube", icon: QURE + "YouTube.png", ruleSets: ["YouTube"] },
      { name: "HBO", icon: QURE + "HBO.png", ruleSets: ["HBO"] },
      { name: "Prime Video", icon: QURE + "Prime_Video.png", ruleSets: ["PrimeVideo"] },
      { name: "Hulu", icon: QURE + "Hulu.png", ruleSets: ["Hulu"] },
      { name: "TikTok", icon: QURE + "TikTok.png", ruleSets: ["TikTok"] },
      { name: "巴哈姆特", icon: QURE + "Bahamut.png", ruleSets: ["Bahamut"] },
    ],
  },
  {
    category: tr("音乐"),
    items: [
      { name: "Spotify", icon: QURE + "Spotify.png", ruleSets: ["Spotify"] },
      { name: "Apple Music", icon: QURE + "Apple_Music.png", ruleSets: ["AppleMusic"] },
      { name: "YouTube Music", icon: QURE + "YouTube_Music.png", ruleSets: ["YouTubeMusic"] },
    ],
  },
  {
    category: tr("社交通讯"),
    items: [
      // WeChat often connects straight to Tencent Cloud overseas IPs (no domain to match);
      // without the ASN rule those fall through to FINAL and images fail over a proxy.
      { name: "Wechat", icon: QURE + "WeChat.png", ruleSets: ["Wechat"], direct: true, rules: "# 微信直连腾讯海外云 IP（无域名），否则会落到兜底规则走代理导致图片收不到\nIP-ASN,132203,no-resolve" },
      { name: "Telegram", icon: QURE + "Telegram.png", ruleSets: ["Telegram"] },
      { name: "X", icon: QURE + "Twitter.png", ruleSets: ["Twitter"] },
      { name: "Discord", icon: QURE + "Discord.png", ruleSets: ["Discord"] },
    ],
  },
  {
    category: tr("常用服务"),
    items: [
      { name: "Google", icon: QURE + "Google_Search.png", ruleSets: ["Google"] },
      { name: "GitHub", icon: QURE + "GitHub.png", ruleSets: ["Github"] },
      { name: "Apple", icon: QURE + "Apple.png", ruleSets: ["Apple"], direct: true },
      { name: "Microsoft", icon: QURE + "Microsoft.png", ruleSets: ["Microsoft"], direct: true },
      { name: "Steam", icon: QURE + "Steam.png", ruleSets: ["Steam"] },
      { name: "Oyunfor", icon: QURE + "Game.png", rules: oyunforRules },
      { name: "PayPal", icon: QURE + "PayPal.png", ruleSets: ["PayPal"] },
    ],
  },
];

/** Groups that collect nodes by kind or region (自建, 香港 … 其他国家). */
export function isNodeGroup(g: EditableGroup): boolean {
  const f = g.nodes;
  return !!f && (f.nodeKind === "selfhosted" || !!f.regions?.length || !!f.excludeRegions?.length);
}

/** New groups go after the preset groups, before the first node group. */
export function insertIndex(groups: EditableGroup[]): number {
  const i = groups.findIndex(isNodeGroup);
  return i < 0 ? groups.length : i;
}

// Broad rules (catch-all lists, GEOIP, FINAL): service rules go in front of them.
// LAN / unban lists stay in front of service rules, so they are not listed.
const broadSets = new Set(["Global", "ChinaMax", "China", "Proxy", "ProxyGFWlist", "ProxyLite", "ChinaDomain", "ChinaIp", "ChinaCompanyIp"]);
const isBroad = (r: Rule) => r.type === "GEOIP" || r.type === "FINAL" || (r.type === "RULE-SET" && broadSets.has(r.value));

/**
 * Adds template groups to the profile: each group offers the country groups (plus DIRECT
 * first for services that usually work without a proxy); its rule sets are added if missing, and existing rules for them are
 * pointed at the new group (new rules go in front of the broad rules).
 * Returns the profile and the new groups' ids.
 */
export function addTemplates(o: EditableProfile, picked: GroupTemplate[]): [EditableProfile, string[]] {
  let groups = [...o.groups];
  let rules: EditableRule[] = [...o.rules];
  const ruleSets = [...o.ruleSets];
  const ids: string[] = [];
  // Country groups (香港 … 其他国家): node groups other than 自建.
  const countryGroups = groups.filter((g) => isNodeGroup(g) && g.nodes?.nodeKind !== "selfhosted");
  const countries = countryGroups.map((g) => g.name);
  const offered = (t: GroupTemplate) => {
    const hit = t.regions?.length ? countryGroups.filter((g) => g.nodes?.regions?.some((r) => t.regions!.includes(r))).map((g) => g.name) : [];
    return hit.length ? hit : countries;
  };
  let at = insertIndex(groups);
  for (const t of picked) {
    if (groups.some((g) => g.name === t.name)) continue;
    const g: EditableGroup = { name: t.name, type: "select", icon: t.icon, members: t.direct ? ["DIRECT", ...offered(t)] : offered(t), _uid: uid() };
    groups = [...groups.slice(0, at), g, ...groups.slice(at)];
    at++;
    ids.push(g._uid!);

    const fresh: EditableRule[] = [];
    for (const name of t.ruleSets ?? []) {
      if (!ruleSets.some((rs) => rs.name === name)) ruleSets.push(acl4ssrFiles[name] ? acl4ssr(name) : bm7(name));
      const existing = rules.filter((r) => r.type === "RULE-SET" && r.value === name);
      if (existing.length) rules = rules.map((r) => (existing.includes(r) ? { ...r, policy: t.name } : r));
      else fresh.push({ type: "RULE-SET", value: name, policy: t.name, _uid: uid() });
    }
    let pendingNote: string | undefined;
    for (const r of extraRules(t.rules, t.name)) {
      if (rules.some((x) => x.type === r.type && x.value === r.value)) {
        pendingNote ??= r.comment; // keep a section heading when its first rule already exists
        continue;
      }
      fresh.push(r.comment || !pendingNote ? r : { ...r, comment: pendingNote });
      pendingNote = undefined;
    }
    const procs: EditableRule[] = [];
    for (const r of extraRules(t.process, t.name)) {
      if (rules.some((x) => x.type === r.type && x.value === r.value)) {
        rules = rules.map((x) => (x.type === r.type && x.value === r.value ? { ...x, policy: t.name } : x));
      } else procs.push(r);
    }
    if (procs.length) {
      procs[0] = { ...procs[0], comment: tr("桌面应用按进程分流（手机端配置自动去掉）") };
      const top = rules.findIndex((x) => x.type !== "PROCESS-NAME" && x.type !== "PROCESS-PATH");
      rules = top < 0 ? [...rules, ...procs] : [...rules.slice(0, top), ...procs, ...rules.slice(top)];
    }
    const pos = rules.findIndex(isBroad);
    rules = pos < 0 ? [...rules, ...fresh] : [...rules.slice(0, pos), ...fresh, ...rules.slice(pos)];
  }
  return [{ ...o, groups, rules, ruleSets }, ids];
}

/** The main regions, in group order, as the server's default profile creates them (profile.mainRegions). */
const mainRegions: [string, string][] = [["HK", "Hong_Kong.png"], ["TW", "Taiwan.png"], ["JP", "Japan.png"], ["SG", "Singapore.png"], ["US", "United_States.png"]];
export const OTHER_GROUP = "其他国家";
const mainCodes = mainRegions.map(([c]) => c);

/** Position of a country group in the default order (main regions, then 其他国家); -1 for other groups. */
function countryRank(g: EditableGroup): number {
  if (!isNodeGroup(g) || g.nodes?.nodeKind === "selfhosted") return -1;
  if (g.nodes?.excludeRegions?.length) return mainCodes.length;
  const i = mainCodes.findIndex((c) => g.nodes?.regions?.includes(c));
  return i < 0 ? mainCodes.length + 1 : i;
}

export interface MissingRegion { code: string; name: string; count: number }

/**
 * Airport nodes in scope whose region has no country group: the country groups are created
 * with the profile, for the regions it had nodes in then, so widening the node scope later
 * leaves the new regions out of every group. code "" stands for 其他国家.
 */
export function missingRegions(groups: EditableGroup[], nodes: Node[], regionName: (code: string) => string): MissingRegion[] {
  const covered = new Set(groups.flatMap((g) => (countryRank(g) >= 0 ? g.nodes?.regions ?? [] : [])));
  const hasOther = groups.some((g) => countryRank(g) === mainCodes.length);
  const counts = new Map<string, number>();
  for (const n of nodes) {
    if (n.info || n.selfHosted) continue;
    const code = mainCodes.includes(n.region) ? n.region : "";
    if (code ? covered.has(code) : hasOther) continue;
    counts.set(code, (counts.get(code) ?? 0) + 1);
  }
  return [...mainCodes, ""].filter((c) => counts.has(c)).map((code) => ({ code, name: code ? regionName(code) : OTHER_GROUP, count: counts.get(code)! }));
}

/**
 * Adds country groups for the missing regions, in the default order among the existing
 * ones, and offers them wherever the other country groups are offered: a new main region
 * joins every group that lists a country group (全局代理, service groups); 其他国家 only
 * the select groups, as in the default profile.
 */
export function addRegionGroups(o: EditableProfile, missing: MissingRegion[]): [EditableProfile, string[]] {
  let groups = [...o.groups];
  const ids: string[] = [];
  const rankOf = new Map<string, number>();
  for (const m of missing) {
    const g: EditableGroup = m.code
      ? { name: m.name, type: "url-test", icon: QURE + mainRegions.find(([c]) => c === m.code)![1], hidden: true, nodes: { regions: [m.code] }, interval: 600, tolerance: 50, _uid: uid() }
      : { name: m.name, type: "select", icon: QURE + "Global.png", hidden: true, nodes: { excludeRegions: mainCodes }, _uid: uid() };
    if (groups.some((x) => x.name === g.name)) continue;
    const rank = countryRank(g);
    rankOf.set(g.name, rank);
    // Before the first country group that comes later in the default order, else after the last node group.
    let at = groups.findIndex((x) => countryRank(x) > rank);
    if (at < 0) {
      const last = groups.findLastIndex(isNodeGroup);
      at = last < 0 ? groups.length : last + 1;
    }
    groups = [...groups.slice(0, at), g, ...groups.slice(at)];
    ids.push(g._uid!);
  }
  const rankByName = new Map(groups.map((g) => [g.name, countryRank(g)]));
  groups = groups.map((g) => {
    if (rankOf.has(g.name)) return g;
    let members = g.members ?? [];
    if (!members.some((m) => (rankByName.get(m) ?? -1) >= 0)) return g;
    for (const [name, rank] of rankOf) {
      if (members.includes(name) || (rank === mainCodes.length && g.type !== "select")) continue;
      // After the last country member that comes earlier in the default order, else before the first one.
      const prev = members.findLastIndex((m) => { const r = rankByName.get(m) ?? -1; return r >= 0 && r < rank; });
      const at = prev >= 0 ? prev + 1 : members.findIndex((m) => (rankByName.get(m) ?? -1) >= 0);
      members = [...members.slice(0, at), name, ...members.slice(at)];
    }
    return members === g.members ? g : { ...g, members };
  });
  return [{ ...o, groups }, ids];
}
