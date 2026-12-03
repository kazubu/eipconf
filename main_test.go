package main

import (
    "fmt"
    "log/slog"
    "net"
    "os"
    "os/exec"
    "path/filepath"
    "reflect"
    "runtime"
    "strings"
    "sync"
    "testing"
)

func TestMain(m *testing.M) {
    // テスト中はWARN以上のみ出力してノイズを減らす
    slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
    os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// exec フェイク: 実行されたコマンドと引数を記録し、コマンドラインごとに
// 事前に登録した出力を返す。コマンド引数のregression testに使う。
// ---------------------------------------------------------------------------

var (
    fakeExecMu    sync.Mutex
    fakeExecCalls [][]string
    fakeExecOut   map[string]string // key: "cmd arg1 arg2 ...", value: stdout
)

func fakeExecCommand(name string, args ...string) *exec.Cmd {
    call := append([]string{name}, args...)
    fakeExecMu.Lock()
    fakeExecCalls = append(fakeExecCalls, call)
    out := fakeExecOut[strings.Join(call, " ")]
    fakeExecMu.Unlock()
    cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--")
    cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "HELPER_STDOUT="+out)
    return cmd
}

// TestHelperProcess はfakeExecCommandから起動される疑似外部コマンド
func TestHelperProcess(t *testing.T) {
    if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
        return
    }
    fmt.Print(os.Getenv("HELPER_STDOUT"))
    os.Exit(0)
}

func useFakeExec(t *testing.T, outputs map[string]string) {
    t.Helper()
    fakeExecMu.Lock()
    fakeExecCalls = nil
    fakeExecOut = outputs
    fakeExecMu.Unlock()
    orig := execCommand
    execCommand = fakeExecCommand
    t.Cleanup(func() { execCommand = orig })
}

func recordedCalls() [][]string {
    fakeExecMu.Lock()
    defer fakeExecMu.Unlock()
    calls := make([][]string, len(fakeExecCalls))
    copy(calls, fakeExecCalls)
    return calls
}

func resetDNSFailureState() {
    dnsFailureState.Range(func(k, _ any) bool {
        dnsFailureState.Delete(k)
        return true
    })
}

// ---------------------------------------------------------------------------
// ifconfig 出力パースのregression test（FreeBSDの実出力形式をサンプルとして固定）
// ---------------------------------------------------------------------------

const sampleIfconfigA = `em0: flags=8863<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	options=4e527bb<RXCSUM,TXCSUM,VLAN_MTU,VLAN_HWTAGGING>
	inet 192.0.2.10 netmask 0xffffff00 broadcast 192.0.2.255
	inet6 2001:db8::10 prefixlen 64
lo0: flags=8049<UP,LOOPBACK,RUNNING,MULTICAST> metric 0 mtu 16384
	inet 127.0.0.1 netmask 0xff000000
gif1: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> metric 0 mtu 1500
	description: AS64496 tunnel
	tunnel inet 192.0.2.10 --> 198.51.100.1
	groups: gif
gif2: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> metric 0 mtu 1280
	tunnel inet6 2001:db8::10 --> 2001:db8:ffff::1
	groups: gif
em0.100: flags=8843<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	groups: vlan
	vlan: 100 vlanproto: 802.1q vlanpcp: 0 parent interface: em0
bridge1: flags=8843<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	id 00:00:00:00:00:00 priority 32768 hellotime 2 fwddelay 15
	member: em0.100 flags=143<LEARNING,DISCOVER,AUTOEDGE,AUTOPTP>
	member: gif1 flags=143<LEARNING,DISCOVER,AUTOEDGE,AUTOPTP>
	groups: bridge
`

const sampleGif1 = `gif1: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> metric 0 mtu 1500
	description: AS64496 tunnel
	tunnel inet 192.0.2.10 --> 198.51.100.1
	groups: gif
`

const sampleGif2 = `gif2: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> metric 0 mtu 1280
	tunnel inet6 2001:db8::10 --> 2001:db8:ffff::1
	groups: gif
`

const sampleBridge1 = `bridge1: flags=8843<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	id 00:00:00:00:00:00 priority 32768 hellotime 2 fwddelay 15
	member: em0.100 flags=143<LEARNING,DISCOVER,AUTOEDGE,AUTOPTP>
	member: gif1 flags=143<LEARNING,DISCOVER,AUTOEDGE,AUTOPTP>
	groups: bridge
`

const sampleVlan100 = `em0.100: flags=8843<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	groups: vlan
	vlan: 100 vlanproto: 802.1q vlanpcp: 0 parent interface: em0
`

const sampleEm0 = `em0: flags=8863<UP,BROADCAST,RUNNING,SIMPLEX,MULTICAST> metric 0 mtu 1500
	inet 192.0.2.10 netmask 0xffffff00 broadcast 192.0.2.255
	inet6 fe80::1%em0 prefixlen 64 scopeid 0x1
	inet6 2001:db8::10 prefixlen 64
`

func TestGetCurrentInterfacesParsesFreeBSDOutput(t *testing.T) {
    useFakeExec(t, map[string]string{
        "ifconfig -a":       sampleIfconfigA,
        "ifconfig gif1":     sampleGif1,
        "ifconfig gif2":     sampleGif2,
        "ifconfig bridge1":  sampleBridge1,
        "ifconfig em0.100":  sampleVlan100,
    })

    gifs, bridges, vlans := getCurrentInterfaces()

    wantGif1 := InterfaceConfig{Src: "192.0.2.10", Dst: "198.51.100.1", IsIPv6: false, TunnelID: "1", Description: "AS64496 tunnel"}
    if got := gifs["gif1"]; !reflect.DeepEqual(got, wantGif1) {
        t.Errorf("gif1 = %+v, want %+v", got, wantGif1)
    }
    wantGif2 := InterfaceConfig{Src: "2001:db8::10", Dst: "2001:db8:ffff::1", IsIPv6: true, TunnelID: "2"}
    if got := gifs["gif2"]; !reflect.DeepEqual(got, wantGif2) {
        t.Errorf("gif2 = %+v, want %+v", got, wantGif2)
    }
    if len(gifs) != 2 {
        t.Errorf("len(gifs) = %d, want 2 (%+v)", len(gifs), gifs)
    }

    wantBridge := BridgeConfig{Members: []string{"em0.100", "gif1"}, TunnelID: "1"}
    if got := bridges["bridge1"]; !reflect.DeepEqual(got, wantBridge) {
        t.Errorf("bridge1 = %+v, want %+v", got, wantBridge)
    }

    if got := vlans["em0.100"]; got != "100" {
        t.Errorf(`vlans["em0.100"] = %q, want "100"`, got)
    }
}

func TestGetInterfaceAddr(t *testing.T) {
    useFakeExec(t, map[string]string{"ifconfig em0": sampleEm0})

    v4, err := getInterfaceAddr("em0", false)
    if err != nil || v4 != "192.0.2.10" {
        t.Errorf("getInterfaceAddr(em0, v4) = %q, %v; want 192.0.2.10", v4, err)
    }
    v6, err := getInterfaceAddr("em0", true)
    if err != nil || v6 != "2001:db8::10" {
        t.Errorf("getInterfaceAddr(em0, v6) = %q, %v; want 2001:db8::10 (リンクローカルはスキップされること)", v6, err)
    }
}

// ---------------------------------------------------------------------------
// applyConfig が発行する ifconfig コマンド列のregression test
// ---------------------------------------------------------------------------

func TestApplyConfigCreateIPv4CommandSequence(t *testing.T) {
    useFakeExec(t, nil)

    configs := []TunnelConfig{{
        TunnelID: "100", SrcAddr: "192.0.2.1", DstAddr: "198.51.100.1",
        VlanID: "100", Description: "AS64496 tunnel",
    }}
    settings := Settings{PhysicalIface: "em0"}

    applyConfig(nil, nil, nil, nil, nil, configs, settings,
        map[string]InterfaceConfig{}, map[string]string{}, map[string]BridgeConfig{}, false)

    want := [][]string{
        {"ifconfig", "gif100", "create"},
        {"ifconfig", "gif100", "tunnel", "192.0.2.1", "198.51.100.1"},
        {"ifconfig", "gif100", "mtu", "1500"},
        {"ifconfig", "gif100", "link0"},
        {"ifconfig", "gif100", "up"},
        {"ifconfig", "gif100", "description", "AS64496 tunnel"},
        {"ifconfig", "em0.100", "create"},
        {"ifconfig", "em0.100", "vlan", "100", "vlandev", "em0", "up"},
        {"ifconfig", "bridge100", "create"},
        {"ifconfig", "bridge100", "addm", "gif100"},
        {"ifconfig", "bridge100", "addm", "em0.100"},
        {"ifconfig", "bridge100", "mtu", "1500"},
        {"ifconfig", "bridge100", "up"},
    }
    if got := recordedCalls(); !reflect.DeepEqual(got, want) {
        t.Errorf("command sequence mismatch:\n got: %v\nwant: %v", got, want)
    }
}

func TestApplyConfigCreateIPv6CommandSequence(t *testing.T) {
    useFakeExec(t, nil)

    configs := []TunnelConfig{{
        TunnelID: "200", SrcAddr: "2001:db8::1", DstAddr: "2001:db8::2", VlanID: "200",
    }}
    settings := Settings{PhysicalIface: "em0"}

    applyConfig(nil, nil, nil, nil, nil, configs, settings,
        map[string]InterfaceConfig{}, map[string]string{}, map[string]BridgeConfig{}, false)

    want := [][]string{
        {"ifconfig", "gif200", "create"},
        {"ifconfig", "gif200", "inet6", "tunnel", "2001:db8::1", "2001:db8::2"},
        {"ifconfig", "gif200", "mtu", "1500"},
        {"ifconfig", "gif200", "link0"},
        {"ifconfig", "gif200", "up"},
        {"ifconfig", "em0.200", "create"},
        {"ifconfig", "em0.200", "vlan", "200", "vlandev", "em0", "up"},
        {"ifconfig", "bridge200", "create"},
        {"ifconfig", "bridge200", "addm", "gif200"},
        {"ifconfig", "bridge200", "addm", "em0.200"},
        {"ifconfig", "bridge200", "mtu", "1500"},
        {"ifconfig", "bridge200", "up"},
    }
    if got := recordedCalls(); !reflect.DeepEqual(got, want) {
        t.Errorf("command sequence mismatch:\n got: %v\nwant: %v", got, want)
    }
}

func TestApplyConfigModifyCommandSequence(t *testing.T) {
    useFakeExec(t, nil)

    configs := []TunnelConfig{{
        TunnelID: "100", SrcAddr: "192.0.2.1", DstAddr: "198.51.100.1",
        VlanID: "100", Description: "AS64496 tunnel",
    }}
    settings := Settings{PhysicalIface: "em0"}
    currentGifs := map[string]InterfaceConfig{
        "gif100": {Src: "192.0.2.1", Dst: "203.0.113.9", IsIPv6: false, TunnelID: "100", Description: "AS64496 tunnel"},
    }
    currentVLANs := map[string]string{"em0.100": "100"}
    currentBridges := map[string]BridgeConfig{
        "bridge100": {Members: []string{"gif100", "em0.100"}, TunnelID: "100"},
    }

    applyConfig(nil, nil, nil, nil, nil, configs, settings,
        currentGifs, currentVLANs, currentBridges, false)

    // dst_addrのみ変更: トンネル再設定のみでVLAN/ブリッジは触らない
    want := [][]string{
        {"ifconfig", "gif100", "tunnel", "192.0.2.1", "198.51.100.1"},
        {"ifconfig", "gif100", "link0"},
        {"ifconfig", "gif100", "up"},
        {"ifconfig", "gif100", "description", "AS64496 tunnel"},
    }
    if got := recordedCalls(); !reflect.DeepEqual(got, want) {
        t.Errorf("command sequence mismatch:\n got: %v\nwant: %v", got, want)
    }
}

func TestApplyConfigUnchangedIssuesNoCommands(t *testing.T) {
    useFakeExec(t, nil)

    configs := []TunnelConfig{{
        TunnelID: "100", SrcAddr: "192.0.2.1", DstAddr: "198.51.100.1",
        VlanID: "100", Description: "AS64496 tunnel",
    }}
    settings := Settings{PhysicalIface: "em0"}
    currentGifs := map[string]InterfaceConfig{
        "gif100": {Src: "192.0.2.1", Dst: "198.51.100.1", IsIPv6: false, TunnelID: "100", Description: "AS64496 tunnel"},
    }
    currentVLANs := map[string]string{"em0.100": "100"}
    currentBridges := map[string]BridgeConfig{
        "bridge100": {Members: []string{"em0.100", "gif100"}, TunnelID: "100"},
    }

    applyConfig(nil, nil, nil, nil, nil, configs, settings,
        currentGifs, currentVLANs, currentBridges, false)

    if got := recordedCalls(); len(got) != 0 {
        t.Errorf("expected no commands, got: %v", got)
    }
}

func TestApplyConfigRemoveCommandSequence(t *testing.T) {
    useFakeExec(t, nil)

    settings := Settings{PhysicalIface: "em0"}
    gifsToRemove := map[string]InterfaceConfig{"gif5": {TunnelID: "5"}}
    bridgesToRemove := map[string]BridgeConfig{"bridge5": {TunnelID: "5"}}
    currentVLANs := map[string]string{"em0.300": "300"}

    applyConfig(nil, nil, gifsToRemove, nil, bridgesToRemove, nil, settings,
        map[string]InterfaceConfig{}, currentVLANs, map[string]BridgeConfig{}, false)

    want := [][]string{
        {"ifconfig", "gif5", "destroy"},
        {"ifconfig", "bridge5", "destroy"},
        {"ifconfig", "em0.300", "destroy"},
    }
    if got := recordedCalls(); !reflect.DeepEqual(got, want) {
        t.Errorf("command sequence mismatch:\n got: %v\nwant: %v", got, want)
    }
}

// ---------------------------------------------------------------------------
// 差分計算・ユーティリティ
// ---------------------------------------------------------------------------

func TestMembersEqual(t *testing.T) {
    if !membersEqual([]string{"a", "b"}, []string{"b", "a"}) {
        t.Error("membersEqual should ignore order")
    }
    if membersEqual([]string{"a"}, []string{"a", "b"}) {
        t.Error("membersEqual should detect length mismatch")
    }
    if membersEqual([]string{"a", "b"}, []string{"a", "c"}) {
        t.Error("membersEqual should detect member mismatch")
    }
}

func TestCalculateDiff(t *testing.T) {
    configs := []TunnelConfig{
        {TunnelID: "1", SrcAddr: "192.0.2.1", DstAddr: "198.51.100.1", VlanID: "100"},          // 変更なし
        {TunnelID: "2", SrcAddr: "192.0.2.1", DstAddr: "198.51.100.2", VlanID: "101"},          // dst変更
        {TunnelID: "3", SrcAddr: "192.0.2.1", DstAddr: "198.51.100.3", VlanID: "102"},          // 新規
    }
    currentGifs := map[string]InterfaceConfig{
        "gif1": {Src: "192.0.2.1", Dst: "198.51.100.1", IsIPv6: false, TunnelID: "1"},
        "gif2": {Src: "192.0.2.1", Dst: "203.0.113.2", IsIPv6: false, TunnelID: "2"},
        "gif9": {Src: "192.0.2.1", Dst: "203.0.113.9", IsIPv6: false, TunnelID: "9"}, // 削除対象
    }
    currentBridges := map[string]BridgeConfig{
        "bridge1": {Members: []string{"gif1", "em0.100"}, TunnelID: "1"},
        "bridge9": {Members: []string{"gif9", "em0.109"}, TunnelID: "9"}, // 削除対象
    }

    gifsToAdd, gifsToModify, gifsToRemove, bridgesToAdd, bridgesToRemove :=
        calculateDiff(currentGifs, currentBridges, configs, "em0")

    if _, ok := gifsToAdd["gif3"]; !ok || len(gifsToAdd) != 1 {
        t.Errorf("gifsToAdd = %v, want only gif3", gifsToAdd)
    }
    if _, ok := gifsToModify["gif2"]; !ok || len(gifsToModify) != 1 {
        t.Errorf("gifsToModify = %v, want only gif2", gifsToModify)
    }
    if _, ok := gifsToRemove["gif9"]; !ok || len(gifsToRemove) != 1 {
        t.Errorf("gifsToRemove = %v, want only gif9", gifsToRemove)
    }
    if _, ok := bridgesToRemove["bridge9"]; !ok || len(bridgesToRemove) != 1 {
        t.Errorf("bridgesToRemove = %v, want only bridge9", bridgesToRemove)
    }
    // bridge2, bridge3 は現状に存在しないので追加対象
    if len(bridgesToAdd) != 2 {
        t.Errorf("bridgesToAdd = %v, want bridge2 and bridge3", bridgesToAdd)
    }
}

// ---------------------------------------------------------------------------
// DNS解決失敗時の通知抑制（Slackスパム対策）
// ---------------------------------------------------------------------------

func TestDNSFailureStateTransitions(t *testing.T) {
    resetDNSFailureState()
    t.Cleanup(resetDNSFailureState)

    if markDNSFailure("t1") {
        t.Error("first failure should return alreadyFailing=false")
    }
    if !markDNSFailure("t1") {
        t.Error("second failure should return alreadyFailing=true")
    }
    if !clearDNSFailure("t1") {
        t.Error("clear after failure should return wasFailing=true")
    }
    if clearDNSFailure("t1") {
        t.Error("clear without failure should return wasFailing=false")
    }
}

func writeConfigFile(t *testing.T, content string) string {
    t.Helper()
    path := filepath.Join(t.TempDir(), "config.json")
    if err := os.WriteFile(path, []byte(content), 0644); err != nil {
        t.Fatal(err)
    }
    return path
}

func TestFetchConfigDNSFailureFallsBackToExistingAddr(t *testing.T) {
    resetDNSFailureState()
    t.Cleanup(resetDNSFailureState)

    // RFC 2606により .invalid は解決されないことが保証されている
    path := writeConfigFile(t, `[{"tunnel_id":"1","src_addr":"192.0.2.1","dst_hostname":"eipconf-test.invalid","vlan_id":"100"}]`)
    currentGifs := map[string]InterfaceConfig{
        "gif1": {Src: "192.0.2.1", Dst: "198.51.100.1", TunnelID: "1"},
    }

    for i := 0; i < 2; i++ { // 2回目は「継続失敗」経路
        configs, err := fetchConfig(path, currentGifs, Settings{})
        if err != nil {
            t.Fatalf("fetchConfig error: %v", err)
        }
        if len(configs) != 1 || configs[0].DstAddr != "198.51.100.1" {
            t.Fatalf("attempt %d: configs = %+v, want existing dst_addr 198.51.100.1", i+1, configs)
        }
    }
    if _, failing := dnsFailureState.Load("1"); !failing {
        t.Error("tunnel 1 should be marked as failing")
    }
}

func TestFetchConfigDNSFailureSkipsTunnelWithoutExistingAddr(t *testing.T) {
    resetDNSFailureState()
    t.Cleanup(resetDNSFailureState)

    path := writeConfigFile(t, `[{"tunnel_id":"1","src_addr":"192.0.2.1","dst_hostname":"eipconf-test.invalid","vlan_id":"100"}]`)

    configs, err := fetchConfig(path, map[string]InterfaceConfig{}, Settings{})
    if err != nil {
        t.Fatalf("fetchConfig error: %v", err)
    }
    if len(configs) != 0 {
        t.Errorf("configs = %+v, want tunnel to be skipped", configs)
    }
    if _, failing := dnsFailureState.Load("1"); !failing {
        t.Error("tunnel 1 should be marked as failing")
    }
}

func TestFetchConfigDNSRecoveryClearsFailureState(t *testing.T) {
    resetDNSFailureState()
    t.Cleanup(resetDNSFailureState)

    ips, err := net.LookupIP("localhost")
    if err != nil {
        t.Skip("localhost cannot be resolved in this environment")
    }
    hasV4 := false
    for _, ip := range ips {
        if ip.To4() != nil {
            hasV4 = true
        }
    }
    if !hasV4 {
        t.Skip("localhost does not resolve to an IPv4 address in this environment")
    }

    markDNSFailure("1") // 失敗中の状態から開始

    path := writeConfigFile(t, `[{"tunnel_id":"1","src_addr":"192.0.2.1","dst_hostname":"localhost","vlan_id":"100"}]`)
    configs, err := fetchConfig(path, map[string]InterfaceConfig{}, Settings{})
    if err != nil {
        t.Fatalf("fetchConfig error: %v", err)
    }
    if len(configs) != 1 || configs[0].DstAddr != "127.0.0.1" {
        t.Fatalf("configs = %+v, want dst_addr 127.0.0.1", configs)
    }
    if _, failing := dnsFailureState.Load("1"); failing {
        t.Error("failure state should be cleared after successful resolution")
    }
}

// ---------------------------------------------------------------------------
// 実機regression test (FreeBSD, 要root)
//
// 実行方法:
//   sudo EIPCONF_IFCONFIG_TEST=1 go test -v -run TestRealIfconfig
// VLAN/bridgeまで含めた完全なテストをするには物理インターフェイスを指定する:
//   sudo EIPCONF_IFCONFIG_TEST=1 EIPCONF_TEST_PHYS_IFACE=em0 go test -v -run TestRealIfconfig
//
// gif31990/gif31991/bridge31990/<iface>.3999 を作成して削除する。
// ifconfigの引数仕様と出力形式がこのツールの想定から変わっていないかを検証する。
// ---------------------------------------------------------------------------

func TestRealIfconfigRegression(t *testing.T) {
    if os.Getenv("EIPCONF_IFCONFIG_TEST") != "1" {
        t.Skip("set EIPCONF_IFCONFIG_TEST=1 to run the real ifconfig regression test (FreeBSD, root required)")
    }
    if runtime.GOOS != "freebsd" {
        t.Skipf("real ifconfig regression test is for FreeBSD, running on %s", runtime.GOOS)
    }
    if os.Geteuid() != 0 {
        t.Skip("root privileges required")
    }

    const (
        gifV4    = "gif31990"
        gifV6    = "gif31991"
        bridge   = "bridge31990"
        testDesc = "eipconf regression test"
    )
    physIface := os.Getenv("EIPCONF_TEST_PHYS_IFACE")
    vlanIface := ""
    if physIface != "" {
        vlanIface = physIface + ".3999"
    }

    // 既存環境を壊さないように、テスト用インターフェイスが存在しないことを確認
    gifs, bridges, vlans := getCurrentInterfaces()
    for _, name := range []string{gifV4, gifV6} {
        if _, exists := gifs[name]; exists {
            t.Fatalf("%s already exists on this machine; aborting to avoid damaging it", name)
        }
    }
    if _, exists := bridges[bridge]; exists {
        t.Fatalf("%s already exists on this machine; aborting", bridge)
    }
    if vlanIface != "" {
        if _, exists := vlans[vlanIface]; exists {
            t.Fatalf("%s already exists on this machine; aborting", vlanIface)
        }
    }

    cleanup := func() {
        for _, name := range []string{bridge, gifV4, gifV6, vlanIface} {
            if name != "" {
                exec.Command("ifconfig", name, "destroy").Run()
            }
        }
    }
    cleanup() // 念のため
    t.Cleanup(cleanup)

    // --- IPv4トンネル: applyConfigと同じコマンド列を実行して引数仕様を検証 ---
    steps := [][]string{
        {gifV4, "create"},
        {gifV4, "tunnel", "192.0.2.1", "192.0.2.2"},
        {gifV4, "mtu", "1500"},
        {gifV4, "link0"},
        {gifV4, "up"},
        {gifV4, "description", testDesc},
        // --- IPv6トンネル ---
        {gifV6, "create"},
        {gifV6, "inet6", "tunnel", "2001:db8::1", "2001:db8::2"},
        {gifV6, "up"},
        // --- ブリッジ ---
        {bridge, "create"},
        {bridge, "addm", gifV4},
        {bridge, "mtu", "1500"},
        {bridge, "up"},
    }
    if vlanIface != "" {
        steps = append(steps,
            []string{vlanIface, "create"},
            []string{vlanIface, "vlan", "3999", "vlandev", physIface, "up"},
            []string{bridge, "addm", vlanIface},
        )
    }
    for _, args := range steps {
        if err := runCommand("ifconfig", args...); err != nil {
            t.Fatalf("ifconfig %v failed: %v (ifconfigの引数仕様が変わった可能性があります)", args, err)
        }
    }

    // --- 実際のifconfig出力をパースして、出力形式の互換性を検証 ---
    gifs, bridges, vlans = getCurrentInterfaces()

    wantV4 := InterfaceConfig{Src: "192.0.2.1", Dst: "192.0.2.2", IsIPv6: false, TunnelID: "31990", Description: testDesc}
    if got, ok := gifs[gifV4]; !ok {
        t.Errorf("%s not found in parsed output (ifconfig -aの出力形式が変わった可能性があります)", gifV4)
    } else if !reflect.DeepEqual(got, wantV4) {
        t.Errorf("%s = %+v, want %+v (ifconfigの出力形式が変わった可能性があります)", gifV4, got, wantV4)
    }

    wantV6 := InterfaceConfig{Src: "2001:db8::1", Dst: "2001:db8::2", IsIPv6: true, TunnelID: "31991"}
    if got, ok := gifs[gifV6]; !ok {
        t.Errorf("%s not found in parsed output", gifV6)
    } else if !reflect.DeepEqual(got, wantV6) {
        t.Errorf("%s = %+v, want %+v", gifV6, got, wantV6)
    }

    gotBridge, ok := bridges[bridge]
    if !ok {
        t.Fatalf("%s not found in parsed output", bridge)
    }
    wantMembers := []string{gifV4}
    if vlanIface != "" {
        wantMembers = append(wantMembers, vlanIface)
    }
    if !membersEqual(gotBridge.Members, wantMembers) {
        t.Errorf("%s members = %v, want %v (member行の形式が変わった可能性があります)", bridge, gotBridge.Members, wantMembers)
    }

    if vlanIface != "" {
        if got := vlans[vlanIface]; got != "3999" {
            t.Errorf("vlans[%s] = %q, want \"3999\" (vlan行の形式が変わった可能性があります)", vlanIface, got)
        }
    }
}
