import type { GuestTrust } from './guestTrust'

export interface Link {
  Title: string
  URL: string
  Icon: string
  Description: string
}
export interface Page {
  Title: string
  Managed: boolean
  Pilot: boolean
  Paused: boolean
  CSRF: string
  Links: Link[]
  Parents: Link[] | null
  Notice: string
  NoticeError: boolean
}
export interface Login extends Page {
  Expired?: boolean
  MinPassword?: number
  Minutes?: number
}
export interface Assignment {
  ID: string
  Organization: string
  Profile: string
  Host: string
  Phase: string
  Reason: string
  Updated: string
  RunnerOnline: boolean
  RunnerLastSeen?: string
  RunnerOfflineSince?: string
  RunnerID: number
  JobID: number
  RunnerPhase?: string
  CurrentJob?: Job
  ReportOnly?: boolean
}
interface Job {
  ID: number
  RepositoryID: number
  Organization: string
  Repository: string
  Name: string
  Profile: string
  Conclusion: string
  URL: string
  Attempt: number
  State: string
  RunnerID: number
  Host: string
  Waiting: { Reason: string; Hosts: string[] | null }
}
export interface Dashboard extends Page {
  Queued: number
  Running: number
  Completed: number
  Jobs: Job[] | null
  Assignments: Assignment[] | null
  Sync: { Organization: string; App: string; Installation: number; LastSuccess: string }[] | null
  Organization: string
  Repository: string
  Host: string
  Profile: string
  Status: string
}
interface Build {
  version?: string
  revision?: string
}
export interface Report {
  resources: {
    os: string
    arch: string
    cpus: number
    free_ram_bytes: number
    profiles?: string[]
    parallel?: number
    profile_slots?: Record<string, number>
    installations?: number[]
    toolchain_error?: string
    toolchains?: Record<string, string>
    disks: { path: string; free_bytes: number }[]
  }
  inventory?: {
    agent: Build
    update?: { id?: string; failed?: boolean }
    runners?: Record<
      string,
      { image?: string; image_id?: string; image_build?: Build; github_runner?: string }
    >
  }
  statuses: { id: string; profile?: string; phase: string; reason?: string }[] | null
}
export interface Host {
  name: string
  enrollment: string
  enrollment_expires?: string
  key_sha256?: string
  last_seen?: string
  report?: Report
  Fresh: boolean
  OfflineSince?: string
  RunnerReportFresh: boolean
  CleanupBlocked?: boolean
  RunnerOfflineSince?: string
  Draining: boolean
  AgentUpdate?: string
  CanUpgradeAgent?: boolean
}
interface Repo {
  id: number
  name: string
}
export interface Connection {
  id: number
  organization: string
  App: string
  State: string
  Pilot: boolean
  Repos: (Repo & { Selected: boolean })[]
}
export interface Limit {
  Scope: string
  Name: string
  Profile: string
  Limits: Partial<
    Record<
      'parallel' | 'reserve_cpu' | 'reserve_ram' | 'reserve_disk' | 'cache_bytes' | 'cache_hours',
      number
    >
  >
}
export interface Admin extends Page {
  ControllerBuild: Build
  HostTimeoutSeconds: number
  RunnerTimeoutSeconds: number
  HasHosts: boolean
  Hosts: Host[] | null
  Connections: Connection[] | null
  Limits: Limit[] | null
  History: { At: string; Actor: string; Action: string; Target: string; Detail: string }[] | null
}
interface ManagedHost {
  Platform: string
  Profiles: string[] | null
  Parallel: number
  ProfileSlots: Record<string, number> | null
  Accounts: Record<number, string> | null
}
interface Installation {
  ID: number
  Organization: string
}
interface App {
  Name: string
  Slug: string
  HookURL: string
  Installations:
    { id: number; organization: string; runner_group_id: number; repositories: Repo[] | null }[] | null
}
export interface Config extends Page {
  Infrastructure?: Infrastructure
  Revision: number
  Parallel: number
  AdminOrigin: string
  AgentOrigin: string
  WebhookOrigin: string
  AdminAccess: string
  Apps: App[] | null
  Hosts: Record<string, ManagedHost> | null
  AgentActions?: Record<string, 'upgrade' | 'update'>
  Host: ManagedHost
  HostName: string
  Profiles: Record<string, { cpus: number; memory_bytes: number; min_free_bytes: number; parallel: number }>
  LinuxProfiles: Record<string, { AMD64Only: boolean; Sudo: boolean; Docker: boolean }>
  Groups: Record<number, string> | null
  SelectedApp: string
  SelectedInstallation: Installation
  Installations: Installation[] | null
  Repositories: Repo[] | null
  RunnerGroups: { ID: number; Name: string }[] | null
  Target?: string
  Manifest?: string
}

export interface VMProvider {
  Manifest?: {
    Checks?: { RootFS: boolean; Network: boolean; DHCP: boolean; GitHub: boolean }
    GuestCIDR?: string
    Trust?: GuestTrust
    FreeRAMMiB?: number
    Timezone?: string
    CPUs: number
    MemoryMiB: number
    DiskGiB: number
    FreeMiB: number
    Git: boolean
    Curl: boolean
    JQ: boolean
    Tar: boolean
    Unzip: boolean
    Node: boolean
    AgentSHA256: string
    RunnerSHA256: string
  }
  Trial?: {
    Metrics?: {
      DiskMiB?: number
      PartitionMiB?: number
      FilesystemMiB?: number
      Network?: boolean
      DHCP?: boolean
      DNS?: boolean
      TLS?: boolean
      Docker?: boolean
      Sudo?: boolean
      FreeRAMMiB?: number
      Timezone?: string
      CPUs: number
      RAMMiB: number
      FreeMiB: number
      Tools: string[] | null
    }
    Instance: string
    Pool: string
    State: string
    Result: string
    CheckedAt: number
  }
  DiskSlot?: string
  Remote?: string
  Kind?: string
  CheckedAt: string
  Permissions: { Privilege: string; Paths: string[] }[] | null
  Name: string
  Endpoint: string
  TokenID: string
  ACLTokenID?: string
  Scope: string
  Version: string
  Node: string
  Storage: string
  ResourcePool: string
  Bridge: string
  VLAN: number
  VMID: number
  LastVMID?: number
  TemplateID: number
  DiskGiB: number
  Arch: string
  AgentVersion: string
  RunnerVersion: string
  Revision: number
  Approved: boolean
  Locked: boolean
  Checked: boolean
  CustomCA: boolean
  Digest: string
  TemplateGiB: number
}
export interface VMPool {
  Alternatives?: {
    Connection: { ID: string; ClusterScope: string }
    Node: string
    Storage: string
    ProviderRevision: number
    TemplateID: number
    VMID: number
    VMIDEnd: number
  }[]
  Lifecycle?: import('./lifecycle').Lifecycle
  GuestTrust?: GuestTrust
  TemplateTest?: boolean
  Priority?: number
  Automatic?: boolean
  VMIDEnd?: number
  IdleSeconds?: number
  Kind: string
  Connection: { ID: string; ClusterScope: string }
  Node: string
  Storage: string
  ResourcePool: string
  TemplateRevision: string
  Resources: {
    Sockets?: number
    CPUModel?: string
    ReserveGiB?: number
    RequireFirewall?: boolean
    CPUs: number
    MemoryMiB: number
    DiskGiB: number
    Network: string
  }
  Installation: number
  RunnerGroupID: number
  Label: string
  MinReady: number
  MaxInstances: number
  MaxCreating: number
  CloneSeconds: number
  Enabled: boolean
  Draining: boolean
  ProviderRevision: number
  VLAN: number
  VMID: number
  TemplateID: number
  InstanceID: string
}
export interface VMInstance {
  AdmissionUntil?: number
  AdmissionLimit?: keyof typeof import('./lifecycle').admissionReasons
  TemplateTest?: boolean
  TemplateResult?: string
  TemplateCheckedAt?: number
  CacheMode?: string
  CacheResult?: string
  CacheDecision?: string
  CacheCheckedAt?: number
  PoolRevision?: number
  TemplateRevision?: string
  AccessPending?: boolean
  Progress?: string
  CloneMS?: number | null
  StartMS?: number | null
  JITMS?: number | null
  DeleteMS?: number | null
  PendingMS?: number | null
  ID: string
  Pool: string
  Provider: string
  Node: string
  ExternalID: string
  State: string
  Task: string
  Assignment: string
  Phase: string
  Generation: number
  Job: number
  Runner: number
  Created: number
  Seen: number
  Consumed: boolean
  Pending: boolean
}
export interface RecoveryEntry {
  Provider?: string
  Pool: string
  Instance: string
  Node: string
  VMID: number
  State: string
  Reason: string
  Assignment: string
  Runner: number
  Job: number
  Busy: boolean
  Finished: boolean
  Phase: string
  RunnerStatus: string
  AccessPending: boolean
}
export type VMBudget = Record<'Instances' | 'Creating' | 'CPUs' | 'MemoryMiB' | 'DiskGiB' | 'IPs', number>
export type MetricName = 'Wait' | 'Clone' | 'Boot' | 'JIT' | 'Job' | 'Cleanup'
export type MonitorLimits = Record<MetricName | 'Pending' | 'Errors', number>
export interface MonitorGroup {
  CPUs: number
  MemoryMiB: number
  DiskGiB: number
  CapacityUnknown: boolean
  OldestInstance: string
  Active: number
  Pending: number
  Unresolved: number
  OperationErrors: number
  ProbeErrors: number
  JobErrors: number
  OldestMS: number
  Warnings: (keyof MonitorLimits | 'Unresolved')[] | null
  Recent:
    | {
        At: number
        Provider: string
        Pool: string
        Instance: string
        Assignment: string
        Job: number
        Kind: 'Operation' | 'Probe' | 'Job'
      }[]
    | null
  Durations: Partial<
    Record<MetricName, { Average: number; P95: number; Max: number; Count: number; Warning: boolean }>
  > | null
}
export interface DiagnosticEntry {
  Instance: string
  ExternalID: string
  Assignment: string
  Provider: string
  Pool: string
  Generation: number
  PoolRevision: number
  Job: number
  Started: number
  Running: number
  Stop: number
  Ended: number
  Changed: number
  Exit: number | null
  Interrupted: boolean
  Incomplete: boolean
  Checked: boolean
  Found: boolean
  Partial: boolean
  TimedOut: boolean
  JobFailed: boolean
  Categories:
    ('launch' | 'disk' | 'memory' | 'dns' | 'tls' | 'access' | 'timeout' | 'connection' | 'other')[] | null
}
export interface PoolUpdate {
  Draft?: VMPool
  Follow: boolean
  Through: number
  Initial: number
  Remaining: number
}
export interface NodeStatus {
  Provider: string
  Maintenance: boolean
  Fresh: boolean
  At: number
  Load: { CPUs: number; TotalMiB: number; FreeMiB: number; CPUPercent: number }
  Booked: VMBudget
  PendingMiB: number
  Busy: number
}
export interface Infrastructure {
  Nodes?: NodeStatus[] | null
  NodeLimits?: { CPUPercent: number; ReserveMiB: number; RequireFresh: boolean }
  Updates?: Record<string, PoolUpdate>
  Diagnostics?: {
    Days: number
    Revision: number
    Page: number
    More: boolean
    Unavailable: boolean
    JobsUnavailable: boolean
    Entries: DiagnosticEntry[] | null
  }
  Thresholds?: MonitorLimits
  Monitoring?: {
    At: number
    Hours: number
    Unavailable: boolean
    JobsUnavailable: boolean
    Total: MonitorGroup
    Pools: Record<string, MonitorGroup>
    Providers: Record<string, MonitorGroup>
  }
  LibvirtAvailable?: boolean
  LibvirtRemotes?: Record<string, string>
  Budgets?: Record<string, VMBudget>
  Usage?: Record<string, VMBudget>
  Recovery?: Record<string, RecoveryEntry[] | null>
  Retrying?: string[]
  Review?: { Token: string; Ready: boolean; Entries: RecoveryEntry[] | null }
  Revision: number
  Providers: Record<string, VMProvider>
  Pools: Record<string, VMPool>
  Versions: Record<string, number>
  Instances: VMInstance[] | null
  RestoreLocked: boolean
}
