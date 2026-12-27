import { useCallback, useEffect, useState } from 'react';
import { Button, Checkbox, Input, Switch, Tab, Tabs } from '@nextui-org/react';
import { AppSelect, SelectItem } from '../components/AppSelect';
import BootRecovery from '../components/BootRecovery';
import GatewayClients from '../components/GatewayClients';
import { Plus, Trash2 } from 'lucide-react';
import { errorMessage, gatewayApi, settingsApi } from '../api';
import { useStore } from '../store';
import type { BootRecoveryStatus, DevicePolicy, GatewayConfig, Settings } from '../store';
import { toast } from '../components/Toast';
import ConfirmModal from '../components/ConfirmModal';
import ListInput from '../components/ListInput';
import { devicePolicyLabels, splitGroupForNewDevice } from '../utils/rulePolicy';
import { t, translateBackend } from '../i18n';

const policyLabels = devicePolicyLabels;
const defaultGateway: GatewayConfig = {
  access_mode: 'full', fakeip_range: '198.18.0.0/15', dns_source: 'client', static_route_confirmed: false,
  enabled: false, lan_interface: '', lan_cidrs: [], lan_address: '', upstream_gateway: '', uplink_interface: '',
  ipv6_mode: 'disabled', nat: false, exclude_cidrs: [], dns_port: 53,
  dhcp: { enabled: false, range_start: '', range_end: '', lease_time: '12h', reservations: [] },
};
interface GatewayStatus {
  boot_recovery?: BootRecoveryStatus;
  sbm_version?: string; core_running?: boolean;
  platform: string; role: string; access_mode?: 'full' | 'dns'; enabled: boolean;
  helper?: { ipv6?: { prefixes: string[]; generation: number; updated_at: string; error?: string } };
  warnings: string[];
  devices: { id: string; name: string; addresses: string[]; enabled: boolean; policy: DevicePolicy; outbound: string; dns: string; explanation: string }[];
}

export default function Gateway() {
  const [draft, setDraft] = useState<Settings | null>(null);
  const [status, setStatus] = useState<GatewayStatus | null>(null);
  const [result, setResult] = useState<{ title: string; data: unknown } | null>(null);
  const [error, setError] = useState('');
  // 发布流程的错误紧邻操作按钮显示；页面较长，仅在顶部显示容易被错过。
  const [deployError, setDeployError] = useState('');
  const [busy, setBusy] = useState('');
  const [confirmation, setConfirmation] = useState<'apply' | 'rollback' | 'restart' | null>(null);
  const [saved, setSaved] = useState(false);
  const [checked, setChecked] = useState(false);
  const [revision, setRevision] = useState(0);
  const fetchSettings = useStore((state) => state.fetchSettings);
  const fetchServiceStatus = useStore((state) => state.fetchServiceStatus);

  const refreshStatus = useCallback(async () => {
    const response = await gatewayApi.status();
    setStatus(response.data.data);
  }, []);

  const autoIPv6Active = Boolean(status?.helper?.ipv6 && status.enabled);
  useEffect(() => {
    if (!autoIPv6Active) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        if (!document.hidden) {
          const response = await gatewayApi.status();
          if (active) setStatus(response.data.data);
        }
      } catch (cause) {
        if (active) setError(errorMessage(cause, t('无法更新网关状态')));
      } finally {
        if (active) timer = setTimeout(poll, 30000);
      }
    };
    timer = setTimeout(poll, 30000);
    return () => { active = false; clearTimeout(timer); };
  }, [autoIPv6Active]);

  useEffect(() => {
    let active = true;
    void Promise.all([settingsApi.get(), gatewayApi.status()]).then(([settingsResponse, statusResponse]) => {
      if (!active) return;
      setDraft(settingsResponse.data.data);
      setStatus(statusResponse.data.data);
      setSaved(true);
    }).catch((cause) => { if (active) setError(errorMessage(cause, t('无法加载部署设置'))); });
    return () => { active = false; };
  }, []);

  const edit = (changes: Partial<Settings>) => {
    setDraft((previous) => previous ? { ...previous, ...changes } : previous);
    setSaved(false); setChecked(false); setResult(null); setDeployError('');
  };

  const action = async (name: 'save' | 'preview' | 'check' | 'apply' | 'rollback' | 'restart') => {
    if (!draft) return;
    setBusy(name); setError(''); setDeployError('');
    if (name !== 'save') setResult(null);
    if (name === 'check' || name === 'apply' || name === 'rollback') setChecked(false);
    try {
      if (name === 'save') {
        const response = await gatewayApi.save(draft);
        if (response.data.data) { setDraft(response.data.data); setRevision((value) => value + 1); }
        await fetchSettings();
        setSaved(true); setChecked(false);
        toast.success(t('部署草案已保存；系统接管状态未改变'));
      } else if (name === 'preview' || name === 'check') {
        const response = name === 'preview' ? await gatewayApi.preview(draft) : await gatewayApi.check(draft);
        setResult({ title: name === 'preview' ? t('预期变更与资源归属') : t('启用前检查'), data: response.data.data });
        // 服务端始终在应用时重新检查；这里只表示用户已阅读检查结果。
        if (name === 'check') {
          const ready = response.data.data?.ok === true || response.data.data?.ready === true;
          setChecked(ready);
          if (!ready) {
            const findings: { severity: string; message: string }[] = response.data.data?.findings || [];
            setDeployError(findings.filter((item) => item.severity === 'error').map((item) => translateBackend(item.message)).join('\n') || t('安全预检未通过，请查看下方检查结果'));
            toast.error(t('安全预检未通过，原因见操作按钮下方'));
          }
        }
      } else if (name === 'restart') {
        await gatewayApi.restartManager(); toast.success(t('管理服务重启已提交，请稍后重新登录'));
      } else {
        const response = name === 'apply' ? await gatewayApi.apply() : await gatewayApi.rollback();
        setResult({ title: name === 'apply' ? t('应用结果') : t('恢复结果'), data: response.data.data });
        const settingsResponse = await settingsApi.get();
        setDraft(settingsResponse.data.data); setRevision((value) => value + 1); setSaved(true); setChecked(false);
        await Promise.all([fetchSettings(), fetchServiceStatus()]);
        toast.success(name === 'apply' ? t('接入配置已应用，请按验证清单检查实际路径') : t('已恢复项目管理的接管资源'));
      }
      await refreshStatus();
    } catch (cause) {
      const message = errorMessage(cause);
      if (name === 'apply' || name === 'rollback') {
        await Promise.allSettled([refreshStatus(), fetchServiceStatus()]);
      }
      if (name === 'save') setError(message);
      else {
        setDeployError(message);
        toast.error(t('操作失败，原因见操作按钮下方'));
      }
    }
    finally { setBusy(''); setConfirmation(null); }
  };

  if (!draft) return <div>{error || t('正在读取部署配置…')}</div>;
  const gateway = { ...defaultGateway, ...draft.gateway, dhcp: { ...defaultGateway.dhcp, ...draft.gateway?.dhcp } };
  const editGateway = (changes: Partial<GatewayConfig>) => edit({ gateway: {
    ...gateway, ...changes,
    ...(('fakeip_range' in changes || 'lan_address' in changes) ? { static_route_confirmed: false } : {}),
  } });
  const groups = draft.device_groups || [];
  const devices = draft.devices || [];
  const dnsRules = draft.split_dns || [];
  const reservations = gateway.dhcp.reservations || [];
  const linux = status?.platform === 'linux';
  const gatewayRole = draft.deployment_role === 'gateway';
  const dnsBypass = gatewayRole && gateway.access_mode === 'dns';
  const routerDNS = dnsBypass && gateway.dns_source === 'router';
  const modeLabel = dnsBypass ? t('DNS 分流旁路') : t('完整网关接管');
  const activeModeLabel = status?.access_mode === 'dns' ? t('DNS 分流旁路') : t('完整网关接管');
  const strictGroups = dnsBypass && groups.some((group) => group.policy === 'strict');
  const routerSourceConflict = routerDNS && (devices.some((device) => device.enabled) || dnsRules.some((rule) => rule.source_cidrs?.length));
  const dnsPrerequisites = !dnsBypass || (gateway.static_route_confirmed && !strictGroups && !routerSourceConflict);
  const selectAccessMode = (access_mode: 'full' | 'dns') => {
    editGateway(access_mode === 'dns' ? {
      access_mode, ipv6_mode: 'disabled', ipv6_lan_source: '', nat: false, dns_port: 53,
      dhcp: { ...gateway.dhcp, enabled: false },
    } : { access_mode, capture_routed_traffic: false });
  };
  const addDevice = (address?: string) => {
    if (gateway.ipv6_lan_source === 'auto' && address?.includes(':')) {
      toast.error(t('自动前缀模式暂不支持固定 IPv6 设备策略；可用设备 IPv4 地址配置'));
      return;
    }
    if (address && devices.some(device => device.addresses.includes(address) || device.addresses.includes(`${address}/32`))) return;
    const group = splitGroupForNewDevice(groups, crypto.randomUUID());
    edit({
      device_groups: groups.some((item) => item.id === group.id) ? groups : [...groups, group],
      devices: [...devices, { id: crypto.randomUUID(), name: address ? t('设备 {address}', { address: address }) : '', addresses: address ? [address] : [], group_id: group.id, enabled: true }],
    });
  };

  return (
    <div className="space-y-6">
      {/* 极客头部与保存草案操作 */}
      <div className="flex flex-col md:flex-row md:items-end justify-between gap-4 border-b border-zinc-200/80 dark:border-white/[0.08] pb-5">
        <div>
          <div className="flex items-center gap-2 mb-1.5 font-mono text-[11px] text-[#ff5722] tracking-wider uppercase font-semibold">
            <span>[ SYSTEM // TOPOLOGY & HARDWARE ]</span>
            <span className="text-zinc-400 dark:text-zinc-600">--</span>
            <span className="text-zinc-500 dark:text-zinc-400">GATEWAY DEPLOYMENT</span>
          </div>
          <h1 className="text-2xl font-bold tracking-tight text-zinc-900 dark:text-white font-sans flex items-center gap-3">{t('部署与设备策略')}</h1>
        </div>

        <div className="flex items-center gap-3 font-mono text-xs">
          <Button
            size="sm"
            className="rounded-[3px] font-mono text-xs bg-[#ff5722] hover:bg-[#ff6e40] text-white font-semibold uppercase tracking-wider shadow-geek-glow"
            isLoading={busy === 'save'}
            isDisabled={!!busy || saved}
            onPress={() => action('save')}
          >{t('保存部署草案')}</Button>
        </div>
      </div>

      {error ? (
        <div role="alert" className="p-3.5 rounded-[3px] bg-rose-500/10 border border-rose-500/30 text-rose-400 font-mono text-xs whitespace-pre-wrap">
          [ERROR] {error}
        </div>
      ) : null}

      {status?.warnings?.filter((warning) => warning !== status.helper?.ipv6?.error).map((warning) => (
        <div key={warning} className="p-3.5 rounded-[3px] bg-amber-500/10 border border-amber-500/30 text-amber-800 dark:text-amber-300 font-mono text-xs">
          [WARNING] {translateBackend(warning)}
        </div>
      ))}

      {/* 部署角色与系统卡片 */}
      <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] overflow-hidden">
        <div className="h-10 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between">
          <span className="font-mono text-xs text-white font-semibold uppercase tracking-wider">
            {t('// 部署角色与目标系统 (TARGET ARCHITECTURE)')}
          </span>
          <div className="flex items-center gap-2 font-mono text-[10px]">
            <span className={`px-2 py-0.5 rounded-[2px] border ${saved ? 'bg-white/[0.04] border-white/[0.08] text-zinc-400' : 'bg-amber-500/10 border-amber-500/30 text-amber-800 dark:text-amber-300'}`}>
              {saved ? 'DRAFT: SAVED' : 'DRAFT: MODIFIED'}
            </span>
            <span className={`px-2 py-0.5 rounded-[2px] border ${status?.enabled ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-400' : 'bg-white/[0.04] border-white/[0.08] text-zinc-500'}`}>
              {status?.enabled ? `${activeModeLabel}: ENABLED` : 'STATUS: STANDBY'}
            </span>
          </div>
        </div>

        <div className="p-5 space-y-4 font-mono text-xs">
          <div className="grid md:grid-cols-2 gap-4">
            <AppSelect
              label={t('部署角色')}
              isDisabled={status?.enabled}
              selectedKeys={[draft.deployment_role || 'desktop']}
              onChange={(event) => edit({ deployment_role: event.target.value as 'desktop' | 'gateway' })}
            >
              <SelectItem key="desktop">{t('单机代理（macOS / Linux）')}</SelectItem>
              <SelectItem key="gateway">{t('家庭接入网关（Linux）')}</SelectItem>
            </AppSelect>

            <div className="p-3 rounded-[3px] bg-black/40 border border-white/[0.06] text-zinc-400 space-y-1">
              <div className="flex flex-wrap gap-x-4 gap-y-1">
                <span>HOST OS: <b className="text-white">{status?.platform || 'UNKNOWN'}</b></span>
                {status?.sbm_version && <span>SBM: <b className="text-white">v{status.sbm_version}</b></span>}
                {status?.core_running !== undefined && <span>CORE: <b className={status.core_running ? 'text-emerald-400' : 'text-amber-400'}>{status.core_running ? 'RUNNING' : 'STOPPED'}</b></span>}
              </div>
              <p className="text-[11px] text-zinc-500">{t('部署角色由人工指定；即便宿主系统为 Linux 也不会自动接管网关。')}</p>
            </div>
          </div>

          {gatewayRole && (
            <div className="space-y-3 pt-2 border-t border-white/[0.06]">
              <AppSelect
                label={t('家庭接入方式')}
                isDisabled={status?.enabled}
                selectedKeys={[gateway.access_mode || 'full']}
                onChange={(event) => selectAccessMode(event.target.value as 'full' | 'dns')}
              >
                <SelectItem key="dns" description={t('主路由下发 DNS 和 FakeIP 静态路由，终端默认网关不变')}>
                  {t('DNS 分流旁路 (推荐低侵入)')}
                </SelectItem>
                <SelectItem key="full" description={t('设备默认网关指向本机，接管完整转发路径')}>
                  {t('完整网关接管 (透明代理)')}
                </SelectItem>
              </AppSelect>
              <p className="text-[11px] text-zinc-500">{t('切换模式前须先恢复当前接管资源；选择 DNS 分流旁路会关闭草案中的 NAT、DHCP 和 IPv6 接管。')}</p>
            </div>
          )}

          <p className="text-[11px] text-zinc-500">{t('单机模式保留 mixed / TUN 配置，不执行 Linux 家庭接管操作。保存、预览、检查不会启用接管；只有确认应用后才改变系统。')}</p>

          {status?.boot_recovery && status.boot_recovery.mode === (gatewayRole ? gateway.access_mode : 'desktop') && (linux || !gatewayRole) && (
            <BootRecovery status={status.boot_recovery} gatewayActive={status.enabled} disabled={!!busy} refresh={refreshStatus} />
          )}

          {status?.enabled && (
            <div className="p-3 rounded-[3px] bg-amber-500/10 border border-amber-500/20 text-amber-800 dark:text-amber-300 text-xs">
              {t('[ALERT] 当前系统已存在生效的接管规则。更改模式、接口或地址池前，请先在下方执行「恢复接管资源」。')}
            </div>
          )}

          {!linux && (
            <div className="p-3 rounded-[3px] bg-white/[0.03] border border-white/[0.06] text-zinc-400 text-xs">{t('当前系统非 Linux，不能执行本地网络接管指令，但可准备草案并查看生成的配置预览。')}</div>
          )}
        </div>
      </div>

      {/* DNS 旁路前提检查卡片 */}
      {dnsBypass && (
        <div className="rounded-[4px] border border-cyan-500/30 bg-[#070b10] overflow-hidden">
          <div className="h-9 px-4 border-b border-cyan-500/20 bg-cyan-950/20 flex items-center justify-between text-cyan-300 font-mono text-xs font-semibold">
            <span>{t('// DNS 分流旁路 · 外部网络拓扑前提声明')}</span>
            <span className="text-[10px] text-cyan-400/80">PREREQUISITES</span>
          </div>
          <div className="p-5 space-y-3 font-mono text-xs text-zinc-300">
            <ol className="list-decimal pl-5 space-y-1.5 leading-relaxed text-zinc-400">
              <li>{t('为旁路设备保留固定 LAN IP。需要接入的终端可手动将 DNS 指向此设备；也可由主路由 DHCP 统一下发，默认网关保持主路由。')}</li>
              <li>{t('在主路由添加静态路由：')}<strong className="text-cyan-300">{gateway.fakeip_range || defaultGateway.fakeip_range} &rarr; {gateway.lan_address || t('旁路 LAN 地址')}</strong>。</li>
              <li>{t('启用后重新连接 WiFi 或更新 DNS 缓存。核对终端没有混用其他 IPv4 / IPv6 DNS 或浏览器安全 DNS，设备无需预先登记。')}</li>
            </ol>
            <div className="pt-2">
              <Checkbox
                isSelected={gateway.static_route_confirmed === true}
                onValueChange={(static_route_confirmed) => editGateway({ static_route_confirmed })}
                classNames={{ label: "text-xs font-mono text-zinc-200" }}
              >{t('我已确认主路由已配置上述 FakeIP 静态路由')}</Checkbox>
            </div>
          </div>
        </div>
      )}

      {/* 详细配置 Tabs */}
      <div key={revision}>
        <Tabs
          aria-label={t('网关配置分类')}
          variant="underlined"
          classNames={{
            tabList: "gap-6 border-b border-white/[0.08] p-0 font-mono text-xs",
            cursor: "w-full bg-[#ff5722]",
            tab: "max-w-fit px-0 h-10 text-zinc-400 data-[selected=true]:text-white",
          }}
        >
          <Tab key="network" title={t('// 接口与接管 (INTERFACES)')}>
            <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] p-5 space-y-4 mt-3">
              <div className="grid md:grid-cols-2 gap-4">
                <Input label={t('LAN 接口')} placeholder="enp1s0" value={gateway.lan_interface} onValueChange={(value) => editGateway({ lan_interface: value })} variant="bordered" classNames={{ inputWrapper: "bg-black/40 border-white/[0.1] rounded-[3px]", label: "font-mono text-xs text-zinc-400", input: "font-mono text-xs text-white" }} />
                <Input label={t('LAN 地址')} placeholder="192.168.1.2" value={gateway.lan_address} onValueChange={(value) => editGateway({ lan_address: value })} variant="bordered" classNames={{ inputWrapper: "bg-black/40 border-white/[0.1] rounded-[3px]", label: "font-mono text-xs text-zinc-400", input: "font-mono text-xs text-white" }} />
                <Input label={t('上游主路由网关')} placeholder="192.168.1.1" value={gateway.upstream_gateway} onValueChange={(value) => editGateway({ upstream_gateway: value })} variant="bordered" classNames={{ inputWrapper: "bg-black/40 border-white/[0.1] rounded-[3px]", label: "font-mono text-xs text-zinc-400", input: "font-mono text-xs text-white" }} />
                <Input label={t('上联接口')} description={t('单网卡旁路可与 LAN 接口相同')} value={gateway.uplink_interface} onValueChange={(value) => editGateway({ uplink_interface: value })} variant="bordered" classNames={{ inputWrapper: "bg-black/40 border-white/[0.1] rounded-[3px]", label: "font-mono text-xs text-zinc-400", input: "font-mono text-xs text-white" }} />
                <ListInput label={t('LAN 网段 (CIDR)')} values={gateway.lan_cidrs || []} onChange={(value) => editGateway({ lan_cidrs: value })} placeholder="192.168.1.0/24" description={gateway.ipv6_lan_source === 'auto' ? t('自动模式只填写 IPv4 网段；请移除旧的 IPv6 前缀') : t('受管网段，每行一个')} />
                <ListInput label={t('接管排除网段')} values={gateway.exclude_cidrs || []} onChange={(value) => editGateway({ exclude_cidrs: value })} description={dnsBypass ? t('不能与 FakeIP 池重叠') : t('例如 Docker 内部网络')} />
                {dnsBypass ? (
                  <Input label={t('FakeIP IPv4 地址池')} value={gateway.fakeip_range || defaultGateway.fakeip_range} placeholder="198.18.0.0/15" description={t('须与主路由静态路由一致')} onValueChange={(fakeip_range) => editGateway({ fakeip_range })} variant="bordered" classNames={{ inputWrapper: "bg-black/40 border-white/[0.1] rounded-[3px]", label: "font-mono text-xs text-zinc-400", input: "font-mono text-xs text-white" }} />
                ) : (
                  <AppSelect label={t('IPv6 策略')} selectedKeys={[gateway.ipv6_mode]} onChange={(event) => editGateway({ ipv6_mode: event.target.value as GatewayConfig['ipv6_mode'], ...(event.target.value === 'disabled' ? { ipv6_lan_source: '' as const } : {}) })}>
                    <SelectItem key="disabled">{t('禁用网关转发 IPv6')}</SelectItem>
                    <SelectItem key="proxy">{t('接管 IPv6')}</SelectItem>
                  </AppSelect>
                )}
                {!dnsBypass && gateway.ipv6_mode === 'proxy' ? (
                  <AppSelect label={t('IPv6 前缀来源')} isDisabled={status?.enabled} selectedKeys={[gateway.ipv6_lan_source || 'manual']} onChange={(event) => editGateway({ ipv6_lan_source: event.target.value as 'manual' | 'auto' })}>
                    <SelectItem key="manual">{t('手动填写 LAN IPv6 前缀')}</SelectItem>
                    <SelectItem key="auto">{t('自动跟随 LAN 前缀')}</SelectItem>
                  </AppSelect>
                ) : null}
                {!dnsBypass && gateway.ipv6_lan_source === 'auto' ? (
                  <p className="md:col-span-2 text-xs leading-relaxed text-zinc-400">{t('由已授权的 LAN 接口自动识别前缀，约每 30 秒更新。管理员须先授权该接口；设备 IPv6 默认路由必须经过本网关。首次切换前先恢复网关、移除手填 IPv6 网段并停用固定 IPv6 设备策略。前缀不可用时保留保护，局域网 IPv6 转发可能暂时受限。')}</p>
                ) : null}
                {status?.helper?.ipv6 ? (
                  <div className="md:col-span-2 rounded border border-white/10 p-3 text-xs space-y-2" aria-label={t('自动 IPv6 运行状态')}>
                    <p>{t('当前 LAN IPv6 前缀：')}{status.helper.ipv6.prefixes.length ? status.helper.ipv6.prefixes.join(t('、')) : t('未发现可用前缀，保护仍保留')}</p>
                    <p className="text-zinc-500">{t('最近前缀变更：')}{status.helper.ipv6.updated_at ? new Date(status.helper.ipv6.updated_at).toLocaleString() : t('暂无')}{' '}{t('· 版本')}{' '}{status.helper.ipv6.generation}</p>
                    {status.helper.ipv6.error ? <p role="alert" className="text-amber-500">{translateBackend(status.helper.ipv6.error)}</p> : null}
                  </div>
                ) : null}
                {!dnsBypass && (
                  <div className="p-3 rounded-[3px] bg-black/40 border border-white/[0.06] flex items-center justify-between">
                    <div>
                      <span className="font-mono text-xs text-zinc-200">{t('启用源地址 NAT')}</span>
                      <p className="text-[10px] font-mono text-zinc-500">{t('仅在回程路由需要时启用；默认保留真实 IP')}</p>
                    </div>
                    <Switch size="sm" isSelected={gateway.nat} onValueChange={(nat) => editGateway({ nat })} classNames={{ wrapper: "group-data-[selected=true]:bg-[#ff5722]" }} />
                  </div>
                )}
              </div>
            </div>
          </Tab>

          <Tab key="devices" title={t('// 设备与策略 (DEVICES)')}>
            <div className="space-y-4 mt-3">
              {gatewayRole && linux ? <GatewayClients onConfigure={addDevice} /> : null}
              {/* 分组管理 */}
              <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] overflow-hidden">
                <div className="h-9 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between">
                  <span className="font-mono text-xs text-white font-semibold">{t('// 策略分组 (POLICY GROUPS)')}</span>
                  <Button size="sm" className="rounded-[2px] font-mono text-xs bg-white/[0.06] text-zinc-200 hover:text-white" startContent={<Plus size={12} />} onPress={() => edit({ device_groups: [...groups, { id: crypto.randomUUID(), name: '', policy: 'split', outbound: 'Proxy' }] })}>{t('添加分组')}</Button>
                </div>
                <div className="p-4 space-y-3 font-mono text-xs">
                  {groups.map((group) => (
                    <div key={group.id} className="grid md:grid-cols-[1fr_1fr_1fr_auto] gap-3 p-3 rounded-[3px] bg-[#07080b] border border-white/[0.05] items-center">
                      <Input label={t('组名')} value={group.name} onValueChange={(name) => edit({ device_groups: groups.map((item) => item.id === group.id ? { ...item, name } : item) })} variant="bordered" classNames={{ inputWrapper: "bg-black/60 border-white/[0.1] rounded-[2px]" }} />
                      <AppSelect label={t('路由策略')} disabledKeys={dnsBypass ? ['strict'] : []} selectedKeys={[group.policy]} onChange={(event) => edit({ device_groups: groups.map((item) => item.id === group.id ? { ...item, policy: event.target.value as DevicePolicy } : item) })}>
                        {Object.entries(policyLabels).map(([value, label]) => <SelectItem key={value}>{t(label)}</SelectItem>)}
                      </AppSelect>
                      <Input label={t('指定代理出站')} placeholder="Proxy" isDisabled={group.policy !== 'strict'} value={group.outbound || ''} onValueChange={(outbound) => edit({ device_groups: groups.map((item) => item.id === group.id ? { ...item, outbound } : item) })} variant="bordered" classNames={{ inputWrapper: "bg-black/60 border-white/[0.1] rounded-[2px]" }} />
                      <Button aria-label={t('删除分组 {p1}', { p1: group.name })} isIconOnly size="sm" className="size-8 rounded-[2px] bg-rose-500/10 text-rose-400 hover:bg-rose-500/20" isDisabled={devices.some((device) => device.group_id === group.id) || reservations.some((reservation) => reservation.group === group.id)} onPress={() => edit({ device_groups: groups.filter((item) => item.id !== group.id) })}>
                        <Trash2 size={14} />
                      </Button>
                    </div>
                  ))}
                </div>
              </div>

              {/* 设备列表 */}
              <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] overflow-hidden">
                <div className="h-9 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between">
                  <span className="font-mono text-xs text-white font-semibold">{t('// 受管设备列表 (LAN HOSTS)')}</span>
                  <Button size="sm" className="rounded-[2px] font-mono text-xs bg-white/[0.06] text-zinc-200 hover:text-white" startContent={<Plus size={12} />} onPress={() => addDevice()}>{t('添加设备')}</Button>
                </div>
                <div className="p-4 space-y-3 font-mono text-xs">
                  {devices.map((device) => (
                    <div key={device.id} className="p-3 rounded-[3px] bg-[#07080b] border border-white/[0.05] space-y-3">
                      <div className="grid md:grid-cols-3 gap-3">
                        <Input label={t('设备名称')} value={device.name} onValueChange={(name) => edit({ devices: devices.map((item) => item.id === device.id ? { ...item, name } : item) })} variant="bordered" classNames={{ inputWrapper: "bg-black/60 border-white/[0.1] rounded-[2px]" }} />
                        <ListInput label="IP / CIDR" values={device.addresses || []} onChange={(addresses) => edit({ devices: devices.map((item) => item.id === device.id ? { ...item, addresses } : item) })} />
                        <AppSelect label={t('所属分组')} selectedKeys={[device.group_id]} onChange={(event) => edit({ devices: devices.map((item) => item.id === device.id ? { ...item, group_id: event.target.value } : item) })}>
                          {groups.map((group) => <SelectItem key={group.id}>{group.name || t('未命名分组')}</SelectItem>)}
                        </AppSelect>
                      </div>
                      <div className="flex justify-between items-center pt-2 border-t border-white/[0.04]">
                        <Switch size="sm" isSelected={device.enabled} onValueChange={(enabled) => edit({ devices: devices.map((item) => item.id === device.id ? { ...item, enabled } : item) })} classNames={{ wrapper: "group-data-[selected=true]:bg-[#ff5722]" }}>{t('启用来源策略')}</Switch>
                        <Button size="sm" className="rounded-[2px] font-mono text-xs bg-rose-500/10 text-rose-400 hover:bg-rose-500/20" onPress={() => edit({ devices: devices.filter((item) => item.id !== device.id) })}>{t('删除设备')}</Button>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          </Tab>

          <Tab key="dns" title={t('// 局域网 DNS (LAN DNS)')}>
            <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] p-5 space-y-4 mt-3 font-mono text-xs">
              <div className="grid md:grid-cols-2 gap-4">
                <Input label={t('LAN DNS 监听端口')} type="number" min={1} max={65535} isReadOnly={dnsBypass} value={String(gateway.dns_port)} description={dnsBypass ? t('DHCP 下发的 DNS 地址使用标准 UDP 53 端口') : undefined} onValueChange={(value) => editGateway({ dns_port: Number(value) })} variant="bordered" classNames={{ inputWrapper: "bg-black/40 border-white/[0.1] rounded-[3px]" }} />
                <div className="p-3 rounded-[3px] bg-black/40 border border-white/[0.06] text-zinc-400">
                  <p>{t('监听配置的 LAN 地址。启用前检查 53 端口与已有 mosdns / dnsmasq 冲突。')}</p>
                </div>
              </div>

              {dnsBypass && (
                <div className="space-y-3 pt-2">
                  <div className="flex items-center justify-between gap-4 rounded-[3px] border border-white/10 p-3">
                    <div>
                      <p className="text-xs text-zinc-200">{t('接收主路由转交的公网 IP 流量')}</p>
                      <p className="mt-1 text-xs leading-relaxed text-zinc-500">{t('迁移已有透明代理时使用。除 FakeIP 外，也接收已经到达本机的真实 IPv4 TCP/UDP，例如 Telegram。需要 root 策略授权；修改前先恢复当前接管。')}</p>
                    </div>
                    <Switch aria-label={t('接收主路由转交的公网 IP 流量')} size="sm" isSelected={gateway.capture_routed_traffic === true} onValueChange={(value) => editGateway({ capture_routed_traffic: value })} classNames={{ wrapper: "group-data-[selected=true]:bg-[#ff5722]" }} />
                  </div>
                  <AppSelect label={t('终端 DNS 接入路径')} selectedKeys={[gateway.dns_source || 'client']} onChange={(event) => editGateway({ dns_source: event.target.value as 'client' | 'router' })}>
                    <SelectItem key="client" description={t('手动设置或 DHCP 下发均可，保留终端真实来源')}>{t('终端直接查询旁路 DNS（推荐）')}</SelectItem>
                    <SelectItem key="router" description={t('DNS 来源合并为主路由，不支持终端来源差异策略')}>{t('主路由作为 DNS 转发器')}</SelectItem>
                  </AppSelect>
                </div>
              )}
            </div>
          </Tab>
        </Tabs>
      </div>

      {/* 检查与安全应用控制台 */}
      <div className="rounded-[4px] border border-white/[0.09] bg-[#0b0c10] overflow-hidden shadow-lg">
        <div className="h-10 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between">
          <span className="font-mono text-xs text-white font-semibold uppercase tracking-wider">
            {t('// 安全验证与系统应用流水线 (EXECUTION PIPELINE)')}
          </span>
          <span className="font-mono text-[10px] text-zinc-500">STAGE: PRE-FLIGHT VERIFIED</span>
        </div>

        <div className="p-5 space-y-4 font-mono text-xs">
          <p className="text-zinc-400 text-xs">
            {t('标准发布流程：保存草案 → 预览变更 → 预检内核环境 → 确认启用应用。')}{t('应用操作会自动重检端口、策略路由与防火墙规则。')}
          </p>

          <div className="flex flex-wrap items-center gap-2.5 pt-2">
            <Button
              size="sm"
              className="rounded-[3px] font-mono text-xs border border-white/[0.1] bg-[#12141d] hover:bg-[#181c28] text-zinc-200"
              isDisabled={!!busy}
              isLoading={busy === 'preview'}
              onPress={() => action('preview')}
            >{t('预览变更差异')}</Button>
            <Button
              size="sm"
              className="rounded-[3px] font-mono text-xs border border-cyan-500/30 bg-cyan-500/10 text-cyan-300 hover:bg-cyan-500/20"
              isDisabled={!!busy || !saved || !linux || !gatewayRole || !dnsPrerequisites}
              isLoading={busy === 'check'}
              onPress={() => action('check')}
            >{t('启用前安全预检')}</Button>
            <Button
              size="sm"
              className="rounded-[3px] font-mono text-xs bg-[#ff5722] hover:bg-[#ff6e40] text-black font-semibold uppercase tracking-wider shadow-geek-glow"
              isDisabled={!!busy || !saved || !checked || !linux || !gatewayRole || !dnsPrerequisites}
              onPress={() => setConfirmation('apply')}
            >{t('确认启用并应用')}</Button>
            <Button
              size="sm"
              className="rounded-[3px] font-mono text-xs border border-rose-500/20 bg-rose-500/10 text-rose-300 hover:bg-rose-500/20"
              isDisabled={!!busy || !linux}
              onPress={() => setConfirmation('rollback')}
            >{t('恢复接管资源')}</Button>
            <Button
              size="sm"
              className="rounded-[3px] font-mono text-xs border border-white/[0.08] bg-white/[0.04] text-zinc-400 hover:text-white"
              isDisabled={!!busy || !linux || !status?.enabled}
              onPress={() => setConfirmation('restart')}
            >{t('重启服务')}</Button>
          </div>

          {deployError && (
            <div role="alert" className="p-3.5 rounded-[3px] bg-rose-500/10 border border-rose-500/30 text-rose-400 whitespace-pre-wrap break-all">
              [ERROR] {deployError}
            </div>
          )}

          {result && (
            <div className="mt-4 rounded-[3px] border border-white/[0.08] bg-[#050608] overflow-hidden">
              <div className="h-8 px-3 border-b border-white/[0.06] bg-[#0c0d12] flex items-center justify-between text-[11px] text-[#ff5722]">
                <span>{result.title}</span>
                <span className="text-zinc-600">JSON STREAM</span>
              </div>
              <pre className="p-4 text-[11px] text-zinc-300 max-h-96 overflow-auto whitespace-pre-wrap break-all selection:bg-[#ff5722]">
                {JSON.stringify(result.data, null, 2)}
              </pre>
            </div>
          )}
        </div>
      </div>

      {/* 设备出站策略预期卡片 */}
      <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] overflow-hidden">
        <div className="h-9 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between">
          <span className="font-mono text-xs text-white font-semibold">{t('// 设备出站预期解析 (EXPECTED POLICIES)')}</span>
        </div>
        <div className="p-4 space-y-2.5 font-mono text-xs">
          {status?.devices?.length ? (
            status.devices.map((device) => (
              <div key={device.id} className="p-3 rounded-[3px] bg-[#07080b] border border-white/[0.05] flex flex-col md:flex-row md:items-center justify-between gap-2">
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-bold text-white">{device.name}</span>
                    <span className="text-[10px] px-1.5 py-0.5 rounded-[2px] bg-white/[0.05] border border-white/[0.08] text-zinc-400">
                      {device.addresses?.join(', ')}
                    </span>
                    {device.enabled === false && <span className="text-[10px] text-zinc-600">DISABLED</span>}
                  </div>
                  <p className="text-[11px] text-zinc-500 mt-1">{device.explanation}</p>
                </div>
                <div className="shrink-0 text-right">
                  <span className="text-xs px-2 py-0.5 rounded-[2px] bg-[#ff5722]/10 border border-[#ff5722]/30 text-[#ff5722]">
                    {policyLabels[device.policy] ? t(policyLabels[device.policy]) : device.policy} &rarr; {device.outbound}
                  </span>
                </div>
              </div>
            ))
          ) : (
            <p className="text-zinc-500 text-center py-4">{t('暂无配置的具体设备策略，所有流量走默认路由规则。')}</p>
          )}
        </div>
      </div>

      <ConfirmModal
        isOpen={confirmation !== null}
        title={confirmation === 'restart' ? t('重启系统管理服务') : confirmation === 'apply' ? t('启用{modeLabel}', { modeLabel: modeLabel }) : t('恢复接管资源')}
        busy={!!busy}
        onClose={() => setConfirmation(null)}
        onConfirm={() => { if (confirmation) void action(confirmation); }}
        confirmLabel={confirmation === 'restart' ? t('重启管理服务') : confirmation === 'apply' ? t('启用并应用') : t('执行恢复')}
      >
        <p className="font-mono text-xs leading-relaxed text-zinc-300">
          {confirmation === 'restart'
            ? t('将通过特权辅助服务重启固定的管理服务。受管内核继续运行，管理会话将失效，请稍后重新登录。')
            : confirmation === 'apply'
            ? (dnsBypass ? t('将在本机启用 LAN DNS 与仅针对 {p1} 的 TCP / UDP TProxy、专用防火墙和策略路由。主路由须下发旁路 DNS 并已有 FakeIP 静态路由；终端默认网关保持原值。', { p1: gateway.fakeip_range }) : t('这会修改此管理服务所在 Linux 主机的网关接管、转发、项目防火墙及可选 DHCP 服务。请确认测试设备、回程路径和维护窗口已经准备好。'))
            : t('将恢复此项目记录的系统状态并关闭接管。请安排主路由 DNS / 路由回退与终端缓存更新。')}
        </p>
        {confirmation === 'apply' && status?.enabled && status.core_running === false && (
          <p className="mt-2 text-xs text-amber-300">{t('当前核心已停止。确认应用后会启动核心，并解除手动停止造成的开机恢复暂停。')}</p>
        )}
      </ConfirmModal>
    </div>
  );
}
