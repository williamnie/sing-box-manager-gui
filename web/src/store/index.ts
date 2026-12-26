import { errorMessage } from '../api';
import { create } from 'zustand';
import { subscriptionApi, filterApi, ruleApi, ruleGroupApi, settingsApi, serviceApi, nodeApi, manualNodeApi, monitorApi } from '../api';
import { toast } from '../components/Toast';
import { t } from '../i18n';

// 类型定义
export interface Subscription {
  id: string;
  name: string;
  url: string;
  node_count: number;
  updated_at: string;
  expire_at?: string;
  traffic?: {
    total: number;
    used: number;
    remaining: number;
  };
  nodes: Node[];
  enabled: boolean;
}

export interface Node {
  tag: string;
  type: string;
  server: string;
  server_port: number;
  country?: string;
  country_emoji?: string;
  extra?: Record<string, unknown>;
}

export interface ManualNode {
  id: string;
  node: Node;
  enabled: boolean;
}

export interface CountryGroup {
  code: string;
  name: string;
  emoji: string;
  node_count: number;
}

export interface URLTestConfig {
  url: string;
  interval: string;
  tolerance: number;
}

export interface Filter {
  node_tags?: string[] | null;
  id: string;
  name: string;
  include: string[];
  exclude: string[];
  include_countries: string[];
  exclude_countries: string[];
  mode: string;
  urltest_config?: URLTestConfig;
  subscriptions: string[];
  all_nodes: boolean;
  enabled: boolean;
}

export interface Rule {
  source_cidrs?: string[];
  network?: ('tcp' | 'udp')[];
  protocol?: string[];
  ports?: number[];
  port_ranges?: string[];
  process_names?: string[];
  id: string;
  name: string;
  rule_type: string;
  values: string[];
  outbound: string;
  enabled: boolean;
  priority: number;
}

export interface RuleGroup {
  id: string;
  name: string;
  site_rules: string[];
  ip_rules: string[];
  outbound: string;
  enabled: boolean;
}

export interface HostEntry {
  id: string;
  domain: string;
  ips: string[];
  enabled: boolean;
}

export interface Settings {
  proxy_plan?: import('../api/proxyPlan').ProxyPlan | null;
  deployment_role?: 'desktop' | 'gateway';
  gateway?: GatewayConfig;
  device_groups?: DeviceGroup[];
  devices?: Device[];
  split_dns?: SplitDNSRule[];
  imported_policy?: Record<string, unknown>;
  singbox_path: string;
  config_path: string;
  mixed_port: number;
  tun_enabled: boolean;
  allow_lan: boolean;              // 允许局域网访问
  proxy_dns: string;
  direct_dns: string;
  hosts?: HostEntry[];           // DNS hosts 映射
  web_port: number;
  clash_api_port: number;
  clash_ui_path: string;
  clash_api_secret: string;        // ClashAPI 密钥
  log_level?: 'trace' | 'debug' | 'info' | 'warn' | 'error' | 'fatal' | 'panic';
  dns_query_log_enabled?: boolean;
  final_outbound: string;
  ruleset_base_url: string;
  auto_apply: boolean;           // 配置变更后自动应用
  subscription_interval: number; // 订阅自动更新间隔 (分钟)
  github_proxy: string;          // GitHub 代理地址
}

export type DevicePolicy = 'split' | 'direct' | 'strict' | 'bypass';
export interface DeviceGroup { id: string; name: string; policy: DevicePolicy; outbound?: string }
export interface Device { id: string; name: string; addresses: string[]; group_id: string; enabled: boolean }
export interface SplitDNSRule { id: string; domain_suffix: string[]; source_cidrs: string[]; server: 'direct' | 'proxy' }
export interface DHCPReservation { mac: string; address: string; hostname: string; group: string; gateway: string }
export interface GatewayConfig {
  capture_routed_traffic?: boolean;
  access_mode?: 'full' | 'dns';
  fakeip_range?: string;
  dns_source?: 'client' | 'router';
  static_route_confirmed?: boolean;
  bypass_cidrs?: string[];
  enabled: boolean;
  lan_interface: string;
  lan_cidrs: string[];
  lan_address: string;
  upstream_gateway: string;
  uplink_interface: string;
  ipv6_mode: 'disabled' | 'proxy';
  ipv6_lan_source?: '' | 'manual' | 'auto';
  nat: boolean;
  exclude_cidrs: string[];
  dns_port: number;
  dhcp: { enabled: boolean; range_start: string; range_end: string; lease_time: string; reservations: DHCPReservation[] };
}

export interface BootRecoveryStatus {
  mode: 'desktop' | 'full' | 'dns';
  enabled: boolean;
  paused: boolean;
  error?: string;
}

export interface ServiceStatus {
  boot_recovery?: BootRecoveryStatus;
  running: boolean;
  pid: number;
  version: string;
  sbm_version: string;
}

export interface ProcessStats {
  pid: number;
  cpu_percent: number;
  memory_mb: number;
}

export interface SystemInfo {
  sbm?: ProcessStats;
  singbox?: ProcessStats;
}

interface AppState {
  // 数据
  subscriptions: Subscription[];
  manualNodes: ManualNode[];
  countryGroups: CountryGroup[];
  filters: Filter[];
  rules: Rule[];
  ruleGroups: RuleGroup[];
  settings: Settings | null;
  serviceStatus: ServiceStatus | null;
  systemInfo: SystemInfo | null;

  // 加载状态
  loading: boolean;

  // 操作
  fetchSubscriptions: () => Promise<void>;
  fetchManualNodes: () => Promise<void>;
  fetchCountryGroups: () => Promise<void>;
  fetchFilters: () => Promise<void>;
  fetchRules: () => Promise<void>;
  fetchRuleGroups: () => Promise<void>;
  fetchSettings: () => Promise<void>;
  fetchServiceStatus: () => Promise<void>;
  fetchSystemInfo: () => Promise<void>;

  addSubscription: (name: string, url: string) => Promise<void>;
  updateSubscription: (id: string, name: string, url: string) => Promise<void>;
  deleteSubscription: (id: string) => Promise<void>;
  refreshSubscription: (id: string) => Promise<void>;
  toggleSubscription: (id: string, enabled: boolean) => Promise<void>;

  // 手动节点操作
  addManualNode: (node: Omit<ManualNode, 'id'>) => Promise<void>;
  updateManualNode: (id: string, node: Partial<ManualNode>) => Promise<void>;
  deleteManualNode: (id: string) => Promise<void>;

  updateSettings: (settings: Settings) => Promise<void>;

  // 规则组操作
  toggleRuleGroup: (id: string, enabled: boolean) => Promise<void>;
  updateRuleGroupOutbound: (id: string, outbound: string) => Promise<void>;

  // 自定义规则操作
  addRule: (rule: Omit<Rule, 'id'>) => Promise<void>;
  updateRule: (id: string, rule: Partial<Rule>) => Promise<void>;
  deleteRule: (id: string) => Promise<void>;

  // 过滤器操作
  addFilter: (filter: Omit<Filter, 'id'>) => Promise<void>;
  updateFilter: (id: string, filter: Partial<Filter>) => Promise<void>;
  deleteFilter: (id: string) => Promise<void>;
  toggleFilter: (id: string, enabled: boolean) => Promise<void>;
}

export const useStore = create<AppState>((set, get) => ({
  subscriptions: [],
  manualNodes: [],
  countryGroups: [],
  filters: [],
  rules: [],
  ruleGroups: [],
  settings: null,
  serviceStatus: null,
  systemInfo: null,
  loading: false,

  fetchSubscriptions: async () => {
    try {
      const res = await subscriptionApi.getAll();
      set({ subscriptions: res.data.data || [] });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchManualNodes: async () => {
    try {
      const res = await manualNodeApi.getAll();
      set({ manualNodes: res.data.data || [] });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchCountryGroups: async () => {
    try {
      const res = await nodeApi.getCountries();
      set({ countryGroups: res.data.data || [] });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchFilters: async () => {
    try {
      const res = await filterApi.getAll();
      set({ filters: res.data.data || [] });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchRules: async () => {
    try {
      const res = await ruleApi.getAll();
      set({ rules: res.data.data || [] });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchRuleGroups: async () => {
    try {
      const res = await ruleGroupApi.getAll();
      set({ ruleGroups: res.data.data || [] });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchSettings: async () => {
    try {
      const res = await settingsApi.get();
      set({ settings: res.data.data });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchServiceStatus: async () => {
    try {
      const res = await serviceApi.status();
      set({ serviceStatus: res.data.data });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  fetchSystemInfo: async () => {
    try {
      const res = await monitorApi.system();
      set({ systemInfo: res.data.data });
    } catch (error) {
      toast.error(errorMessage(error, t('请求失败，请检查管理服务')));
    }
  },

  addSubscription: async (name: string, url: string) => {
    set({ loading: true });
    try {
      await subscriptionApi.add(name, url);
      await get().fetchSubscriptions();
      toast.success(t('订阅添加成功'));
    } catch (error) {
      toast.error(errorMessage(error, t('添加订阅失败')));
      throw error;
    } finally {
      set({ loading: false });
    }
  },

  updateSubscription: async (id: string, name: string, url: string) => {
    set({ loading: true });
    try {
      await subscriptionApi.update(id, { name, url });
      await get().fetchSubscriptions();
      toast.success(t('订阅更新成功'));
    } catch (error) {
      toast.error(errorMessage(error, t('更新订阅失败')));
      throw error;
    } finally {
      set({ loading: false });
    }
  },

  deleteSubscription: async (id: string) => {
    try {
      await subscriptionApi.delete(id);
      await get().fetchSubscriptions();
      toast.success(t('订阅已删除'));
    } catch (error) {

      toast.error(errorMessage(error, t('删除订阅失败')));
    }
  },

  refreshSubscription: async (id: string) => {
    set({ loading: true });
    try {
      const res = await subscriptionApi.refresh(id);
      await get().fetchSubscriptions();
      await get().fetchCountryGroups();
      // 自动应用失败的提示由 API 拦截器统一显示。
      if (!res.data.warning) toast.success(t('订阅刷新成功'));
    } catch (error) {

      toast.error(errorMessage(error, t('刷新订阅失败')));
    } finally {
      set({ loading: false });
    }
  },

  toggleSubscription: async (id: string, enabled: boolean) => {
    const subscription = get().subscriptions.find(s => s.id === id);
    if (subscription) {
      try {
        const res = await subscriptionApi.update(id, { ...subscription, enabled });
        await get().fetchSubscriptions();
        await get().fetchCountryGroups();
        if (res.data.warning) {
          toast.info(res.data.warning);
        } else {
          toast.success(t('订阅已{p1}', { p1: enabled ? t('启用') : t('禁用') }));
        }
      } catch (error) {

        toast.error(errorMessage(error, t('切换订阅状态失败')));
      }
    }
  },

  addManualNode: async (node: Omit<ManualNode, 'id'>) => {
    try {
      const res = await manualNodeApi.add(node);
      await get().fetchManualNodes();
      await get().fetchCountryGroups();
      if (res.data.warning) {
        toast.info(res.data.warning);
      } else {
        toast.success(t('节点添加成功'));
      }
    } catch (error) {

      toast.error(errorMessage(error, t('添加节点失败')));
      throw error;
    }
  },

  updateManualNode: async (id: string, node: Partial<ManualNode>) => {
    try {
      const res = await manualNodeApi.update(id, node);
      await get().fetchManualNodes();
      await get().fetchCountryGroups();
      if (res.data.warning) {
        toast.info(res.data.warning);
      } else {
        toast.success(t('节点更新成功'));
      }
    } catch (error) {

      toast.error(errorMessage(error, t('更新节点失败')));
      throw error;
    }
  },

  deleteManualNode: async (id: string) => {
    try {
      const res = await manualNodeApi.delete(id);
      await get().fetchManualNodes();
      await get().fetchCountryGroups();
      if (res.data.warning) {
        toast.info(res.data.warning);
      } else {
        toast.success(t('节点已删除'));
      }
    } catch (error) {

      toast.error(errorMessage(error, t('删除节点失败')));
    }
  },

  updateSettings: async (settings: Settings) => {
    const res = await settingsApi.update(settings);
    // 使用后端返回的数据（可能包含自动生成的密钥）。错误由调用方展示。
    set({ settings: res.data.data || settings });
  },

  toggleRuleGroup: async (id: string, enabled: boolean) => {
    const ruleGroup = get().ruleGroups.find(r => r.id === id);
    if (ruleGroup) {
      try {
        const res = await ruleGroupApi.update(id, { ...ruleGroup, enabled });
        await get().fetchRuleGroups();
        if (res.data.warning) {
          toast.info(res.data.warning);
        } else {
          toast.success(t('规则组已{p1}', { p1: enabled ? t('启用') : t('禁用') }));
        }
      } catch (error) {

        toast.error(errorMessage(error, t('更新规则组失败')));
      }
    }
  },

  updateRuleGroupOutbound: async (id: string, outbound: string) => {
    const ruleGroup = get().ruleGroups.find(r => r.id === id);
    if (ruleGroup) {
      try {
        const res = await ruleGroupApi.update(id, { ...ruleGroup, outbound });
        await get().fetchRuleGroups();
        if (res.data.warning) {
          toast.info(res.data.warning);
        } else {
          toast.success(t('规则组出站已更新'));
        }
      } catch (error) {

        toast.error(errorMessage(error, t('更新规则组出站失败')));
      }
    }
  },

  addRule: async (rule: Omit<Rule, 'id'>) => {
    try {
      const res = await ruleApi.add(rule);
      await get().fetchRules();
      if (res.data.warning) {
        toast.info(res.data.warning);
      } else {
        toast.success(t('规则添加成功'));
      }
    } catch (error) {

      toast.error(errorMessage(error, t('添加规则失败')));
      throw error;
    }
  },

  updateRule: async (id: string, rule: Partial<Rule>) => {
    try {
      const res = await ruleApi.update(id, rule);
      await get().fetchRules();
      if (res.data.warning) {
        toast.info(res.data.warning);
      } else {
        toast.success(t('规则更新成功'));
      }
    } catch (error) {

      toast.error(errorMessage(error, t('更新规则失败')));
      throw error;
    }
  },

  deleteRule: async (id: string) => {
    try {
      const res = await ruleApi.delete(id);
      await get().fetchRules();
      if (res.data.warning) {
        toast.info(res.data.warning);
      } else {
        toast.success(res.data.application === 'applied' ? t('规则已删除并应用，sing-box 已自动重启') : t('规则已删除，请在配置审阅中检查并应用'));
      }
    } catch (error: unknown) {
      toast.error(errorMessage(error, t('删除规则失败')));
      throw error;
    }
  },

  addFilter: async (filter: Omit<Filter, 'id'>) => {
    try {
      const res = await filterApi.add(filter);
      await get().fetchFilters();
      if (!res.data.warning) toast.success(res.data.application === 'applied' ? t('过滤器已添加并应用') : t('过滤器已保存，需应用配置后生效'));
    } catch (error) {

      toast.error(errorMessage(error, t('添加过滤器失败')));
      throw error;
    }
  },

  updateFilter: async (id: string, filter: Partial<Filter>) => {
    try {
      const res = await filterApi.update(id, filter);
      await get().fetchFilters();
      if (!res.data.warning) toast.success(res.data.application === 'applied' ? t('过滤器已更新并应用') : t('过滤器已保存，需应用配置后生效'));
    } catch (error) {

      toast.error(errorMessage(error, t('更新过滤器失败')));
      throw error;
    }
  },

  deleteFilter: async (id: string) => {
    try {
      const res = await filterApi.delete(id);
      await get().fetchFilters();
      if (!res.data.warning) toast.success(res.data.application === 'applied' ? t('过滤器已删除并应用') : t('过滤器删除已保存，需应用配置后生效'));
    } catch (error) {

      toast.error(errorMessage(error, t('删除过滤器失败')));
      throw error;
    }
  },

  toggleFilter: async (id: string, enabled: boolean) => {
    const filter = get().filters.find(f => f.id === id);
    if (filter) {
      try {
        const res = await filterApi.update(id, { ...filter, enabled });
        await get().fetchFilters();
        if (!res.data.warning) toast.success(res.data.application === 'applied' ? t('过滤器已{p1}并应用', { p1: enabled ? t('启用') : t('关闭') }) : t('过滤器状态已保存，需应用配置后生效'));
      } catch (error) {

        toast.error(errorMessage(error, t('切换过滤器状态失败')));
        await get().fetchFilters();
      }
    }
  },
}));
