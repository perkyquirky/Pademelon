// demo.js takes the place of the Pademelon server on the website. The page
// around it is the real page of Pademelon. This script answers each API
// call with sample data, and keeps the changes in memory. A reload starts
// again with the first data. No request leaves the browser.
(function () {
  "use strict";

  // --- language ---------------------------------------------------------
  // The server chooses the language from the cookie, then from the browser.
  // The page has the English catalog. For another language, get the catalog
  // now, because i18n.js reads the block as soon as it starts.
  const block = document.getElementById("pd-i18n");
  const text = JSON.parse(block.textContent);
  const codes = text.languages.map((l) => l.code);
  const cookie = /(?:^|; )pademelon_lang=([^;]+)/.exec(document.cookie);
  const wanted = (cookie ? [decodeURIComponent(cookie[1])] : []).concat(navigator.languages || []);
  let lang = "en";
  for (const w of wanted) {
    const base = w.split("-")[0].toLowerCase();
    const hit = codes.find((c) => c.toLowerCase() === w.toLowerCase()) ||
      codes.find((c) => c.split("-")[0] === base);
    if (hit) { lang = hit; break; }
  }
  if (lang !== "en") {
    try {
      const req = new XMLHttpRequest();
      req.open("GET", "i18n/" + lang + ".json", false);
      req.send();
      if (req.status !== 200) throw new Error("HTTP " + req.status);
      text.cat = JSON.parse(req.responseText);
      text.lang = lang;
      text.dir = lang === "ar" ? "rtl" : "ltr";
      block.textContent = JSON.stringify(text);
      document.documentElement.lang = lang;
      document.documentElement.dir = text.dir;
    } catch (e) { /* the page stays in English */ }
  }

  // The upgrade notice is for people who had an older version.
  try { localStorage.setItem("pademelon.notice", "2.0"); } catch (e) {}

  // --- sample data ------------------------------------------------------
  const GiB = 2 ** 30, MiB = 2 ** 20, KiB = 2 ** 10;
  const now = () => Math.floor(Date.now() / 1000);
  const DAY = 86400;
  const LINUX_AGENT = ["guest-fstrim", "guest-set-time", "guest-set-user-password",
    "guest-ssh-add-authorized-keys", "guest-ssh-get-authorized-keys", "guest-fsfreeze-freeze", "guest-shutdown"];
  const WINDOWS_AGENT = LINUX_AGENT.filter((c) => !c.includes("ssh"));

  function vm(id, name, over) {
    const mac = "00:a0:98:3c:5e:" + (16 + id * 7).toString(16);
    return Object.assign({
      domain: id + "_" + name, id, name, uuid: "00000000-0000-4000-8000-00000000000" + id,
      state: "running", running: true, vcpus: 2,
      memTotalKiB: 4 * GiB / KiB, memUsedKiB: 1.6 * GiB / KiB, memKnown: true,
      cpuPercent: 4, cpuKnown: true, agent: "ok", hostname: name,
      os: "Debian GNU/Linux 13 (trixie)", kernel: "6.12.48+deb13-amd64", agentVersion: "10.0.2",
      clockDriftKnown: true, clockDriftSeconds: 0, agentCommands: LINUX_AGENT, users: [],
      interfaces: [{ name: "ens3", mac, ipv4: ["192.168.1." + (40 + id)], ipv6: [], virtual: false }],
      filesystems: [{ mountpoint: "/", type: "ext4", usedBytes: 11 * GiB, totalBytes: 31 * GiB }],
      disks: [{ dev: "vda", source: "/dev/zvol/tank/vms/" + name + "-disk0", format: "raw", bus: "virtio",
        capacityBytes: 32 * GiB, rdBytesPs: 0, wrBytesPs: 14 * KiB, ratesKnown: true }],
      nics: [{ device: "vnet" + id, mac, guestName: "ens3", rxBytesPs: 3 * KiB, txBytesPs: 1.4 * KiB, ratesKnown: true }],
      stale: false,
    }, over);
  }

  const DOWN = { state: "stopped", running: false, memKnown: false, cpuKnown: false, agent: "disconnected",
    hostname: "", os: "", kernel: "", agentVersion: "", clockDriftKnown: false, agentCommands: [], users: [],
    interfaces: [], filesystems: [] };

  let vms = [
    vm(1, "docker-host", { vcpus: 6, memTotalKiB: 16 * GiB / KiB, memUsedKiB: 9.3 * GiB / KiB, cpuPercent: 21,
      os: "Ubuntu 24.04.3 LTS", kernel: "6.8.0-88-generic",
      filesystems: [
        { mountpoint: "/", type: "ext4", usedBytes: 24 * GiB, totalBytes: 62 * GiB },
        { mountpoint: "/var/lib/docker", type: "xfs", usedBytes: 141 * GiB, totalBytes: 200 * GiB }],
      disks: [
        { dev: "vda", source: "/dev/zvol/tank/vms/docker-host-disk0", format: "raw", bus: "virtio",
          capacityBytes: 64 * GiB, rdBytesPs: 38 * KiB, wrBytesPs: 412 * KiB, ratesKnown: true },
        { dev: "vdb", source: "/dev/zvol/fast/vms/docker-host-data", format: "raw", bus: "virtio",
          capacityBytes: 200 * GiB, rdBytesPs: 1.2 * MiB, wrBytesPs: 3.4 * MiB, ratesKnown: true }],
      nics: [{ device: "vnet1", mac: "00:a0:98:3c:5e:17", guestName: "ens3", rxBytesPs: 2.1 * MiB, txBytesPs: 640 * KiB, ratesKnown: true }] }),
    vm(2, "windows-server", { vcpus: 4, memTotalKiB: 8 * GiB / KiB, memUsedKiB: 5.1 * GiB / KiB, cpuPercent: 9,
      hostname: "WIN-FILES", os: "Microsoft Windows Server 2022 Standard", kernel: "20348", clockDriftSeconds: 41,
      agentVersion: "109.1.0", agentCommands: WINDOWS_AGENT,
      users: [{ user: "Administrator", loginTime: now() - 5400 }],
      interfaces: [{ name: "Ethernet", mac: "00:a0:98:3c:5e:1e", ipv4: ["192.168.1.42"], ipv6: [], virtual: false }],
      filesystems: [
        { mountpoint: "C:\\", type: "NTFS", usedBytes: 74 * GiB, totalBytes: 79 * GiB },
        { mountpoint: "D:\\", type: "NTFS", usedBytes: 212 * GiB, totalBytes: 500 * GiB }] ,
      nics: [{ device: "vnet2", mac: "00:a0:98:3c:5e:1e", guestName: "Ethernet", rxBytesPs: 46 * KiB, txBytesPs: 210 * KiB, ratesKnown: true }] }),
    vm(3, "home-automation", { cpuPercent: 3 }),
    vm(4, "dns", { vcpus: 1, memTotalKiB: 512 * MiB / KiB, memUsedKiB: 96 * MiB / KiB, cpuPercent: 1,
      os: "Alpine Linux v3.23", kernel: "6.18.2-0-virt",
      filesystems: [{ mountpoint: "/", type: "ext4", usedBytes: 0.4 * GiB, totalBytes: 3.6 * GiB }] }),
    vm(5, "build-box", Object.assign({}, DOWN, { state: "paused", vcpus: 8, memTotalKiB: 12 * GiB / KiB })),
    vm(6, "test-lab", Object.assign({}, DOWN)),
  ];

  const saved = {}; // the guest data of a VM, for the next start
  for (const v of vms) saved[v.domain] = v.running ? Object.assign({}, v) : vm(v.id, v.name, { vcpus: v.vcpus, memTotalKiB: v.memTotalKiB });

  const stamp = (t) => {
    const d = new Date(t * 1000), p = (n) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}_${p(d.getHours())}-${p(d.getMinutes())}`;
  };
  const at = (daysAgo, hour) => { const d = new Date(); d.setDate(d.getDate() - daysAgo); d.setHours(hour, 0, 0, 0); return Math.floor(d / 1000); };
  const zvols = (v) => v.disks.map((d) => d.source.replace("/dev/zvol/", ""));
  const snap = (dataset, name, created, used) => ({ id: dataset + "@" + name, dataset, name, created, used });

  const snapshots = {};
  for (const v of vms) {
    const ds = zvols(v)[0];
    snapshots[v.domain] = [1, 2, 3].map((n) => {
      const t = at(n, 3);
      return snap(ds, "pademelon-auto-" + stamp(t), t, (40 + n * 57 + v.id * 13) * MiB);
    });
    snapshots[v.domain].push(snap(ds, "before-upgrade", at(9, 19), 1.3 * GiB));
  }

  const sched = (over) => Object.assign({ minute: "0", hour: "3", dom: "*", month: "*", dow: "*", begin: "00:00", end: "23:59" }, over);
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  const done = (daysAgo, hour) => ({ state: "SUCCESS", when: new Date(at(daysAgo, hour) * 1000).toISOString() });
  let tasks = [
    { id: 1, dataset: "tank/vms/docker-host-disk0", vms: ["1_docker-host"], runner: "pademelon", recursive: false, enabled: false,
      schedule: sched(), lifetimeValue: 2, lifetimeUnit: "WEEK", namingSchema: "pademelon-auto-%Y-%m-%d_%H-%M", state: done(1, 3) },
    { id: 2, dataset: "tank/vms/windows-server-disk0", vms: ["2_windows-server"], runner: "pademelon", recursive: false, enabled: false,
      schedule: sched({ hour: "4", dow: "sun" }), lifetimeValue: 3, lifetimeUnit: "MONTH", namingSchema: "pademelon-auto-%Y-%m-%d_%H-%M", state: done(2, 4) },
    { id: 3, dataset: "fast/vms", vms: ["1_docker-host"], runner: "truenas", recursive: true, enabled: true,
      schedule: sched({ hour: "*/6" }), lifetimeValue: 5, lifetimeUnit: "DAY", namingSchema: "auto-%Y-%m-%d_%H-%M", state: done(1, 18) },
  ];
  const replications = [{ id: 1, name: "VM disks to the backup pool", enabled: true, sources: ["tank/vms"], target: "backup/vms",
    transport: "LOCAL", auto: true, vms: vms.filter((v) => v.id !== 5).map((v) => v.domain), state: done(1, 5) }];
  let trim = { on: true, source: "truenas", canSave: true, timezone: zone, text: "0 5 * * sun",
    schedule: { minute: "0", hour: "5", dom: "*", month: "*", dow: "sun" } };

  const DATASETS = ["tank", "tank/iso", "tank/vms", "fast", "fast/vms", "backup"];
  const ISOS = ["debian-13.2.0-amd64-netinst.iso", "ubuntu-24.04.3-live-server-amd64.iso", "virtio-win.iso"];
  const IMAGES = [{ name: "debian-13-generic-amd64.qcow2", size: 426 * MiB }];

  const configs = {};
  let nextDevice = 100;
  function config(v) {
    if (!configs[v.domain]) {
      const devices = zvols(v).map((z) => ({ id: nextDevice++, dtype: "DISK", attributes: { path: "/dev/zvol/" + z, type: "VIRTIO" } }));
      devices.push({ id: nextDevice++, dtype: "NIC", attributes: { nic_attach: "br0", type: "VIRTIO" } });
      devices.push({ id: nextDevice++, dtype: "DISPLAY", attributes: { type: "VNC", port: 5900 + v.id, bind: "0.0.0.0", password: "sample" } });
      configs[v.domain] = { vm: { videoModel: "", name: v.name, description: "", vcpus: 1, cores: v.vcpus, threads: 1,
        cpuMode: "HOST-PASSTHROUGH", memoryMiB: v.memTotalKiB / 1024, bootloader: "UEFI", time: "LOCAL", autostart: v.running }, devices };
    }
    return Object.assign({ isos: ISOS, bridges: ["br0"], diskImages: IMAGES }, configs[v.domain]);
  }

  const sshKeys = ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAISampleKeyForTheDemo admin@laptop"];

  // --- jobs -------------------------------------------------------------
  // A job goes through its steps on a timer. The page polls it, as it does
  // with the real server. The effect applies at the end of the job.
  const STEP_MS = 1500;
  const jobs = [];
  function job(action, domain, steps, effect) {
    const j = { id: "demo-" + (jobs.length + 1), action, domain, state: "running", requested: new Date().toISOString(),
      steps: steps.map((name) => ({ name, state: "pending" })) };
    jobs.push(j);
    const end = () => { if (effect) effect(); j.state = "ok"; };
    if (!steps.length) setTimeout(end, STEP_MS);
    else {
      let i = 0;
      j.steps[0].state = "active";
      const timer = setInterval(() => {
        j.steps[i++].state = "done";
        if (i < j.steps.length) j.steps[i].state = "active";
        else { clearInterval(timer); end(); }
      }, STEP_MS);
    }
    return reply(j, 202);
  }

  const stop = (v) => { saved[v.domain] = Object.assign({}, v); Object.assign(v, DOWN); };
  // An edit or a move can change a stopped VM, so its hardware stays as it is.
  const start = (v) => {
    if (v.running) return;
    const { vcpus, memTotalKiB, disks } = v;
    Object.assign(v, saved[v.domain], { state: "running", running: true, users: [], clockDriftSeconds: 0, vcpus, memTotalKiB, disks });
  };
  const takeSnapshot = (domain, dataset, name) => { (snapshots[domain] = snapshots[domain] || []).unshift(snap(dataset, name, now(), 0)); };

  function act(v, verb, body) {
    switch (verb) {
      case "start": return job(verb, v.domain, [], () => start(v));
      case "shutdown": case "force-off": return job(verb, v.domain, [], () => stop(v));
      case "pause": return job(verb, v.domain, [], () => { saved[v.domain] = Object.assign({}, v); Object.assign(v, DOWN, { state: "paused" }); });
      case "resume": return job(verb, v.domain, [], () => start(v));
      case "reboot": return job(verb, v.domain, ["stop", "verify", "start"], () => { v.users = []; });
      case "sync-clock": return job(verb, v.domain, [], () => { v.clockDriftSeconds = 0; });
      case "snapshot": return job(verb, v.domain, ["prepare", "snapshot", "resume"], () => {
        const name = body.name || "pademelon-" + v.name + "-" + stamp(now());
        for (const z of zvols(v)) takeSnapshot(v.domain, z, name);
      });
      case "update": return job(verb, v.domain, [], () => {
        const c = config(v).vm;
        Object.assign(c, body);
        v.vcpus = (c.vcpus || 1) * (c.cores || 1) * (c.threads || 1);
        v.memTotalKiB = c.memoryMiB * 1024;
      });
      case "device-update": return job(verb, v.domain, [], () => {
        const d = config(v).devices.find((x) => x.id === body.device);
        if (d) Object.assign(d.attributes, body.attributes);
      });
      case "device-delete": return job(verb, v.domain, [], () => {
        config(v);
        configs[v.domain].devices = configs[v.domain].devices.filter((x) => x.id !== body.device);
      });
      case "device-add": return job(verb, v.domain, [], () => {
        config(v);
        const add = (dtype, attributes) => configs[v.domain].devices.push({ id: nextDevice++, dtype, attributes });
        if (body.iso) add("CDROM", { path: "/mnt/" + (body.iso.dataset || "tank/iso") + "/" + body.iso.name });
        if (body.disk) add("DISK", { path: "/dev/zvol/" + body.disk.location + "/" + body.disk.zvol, type: body.disk.bus || "VIRTIO" });
        if (body.nic) add("NIC", { nic_attach: body.nic.attach, type: body.nic.type || "VIRTIO" });
        if (body.display) add("DISPLAY", body.display);
      });
      case "zvol-move": return job(verb, v.domain, ["check", "copy", "repoint", "tasks"], () => {
        config(v);
        const d = configs[v.domain].devices.find((x) => x.id === body.device);
        if (!d) return;
        const from = d.attributes.path, to = "/dev/zvol/" + body.target + "/" + body.name;
        d.attributes.path = to;
        for (const x of v.disks) if (x.source === from) x.source = to;
        const cut = (p) => p.replace("/dev/zvol/", "");
        for (const s of snapshots[v.domain] || []) if (s.dataset === cut(from)) { s.dataset = cut(to); s.id = s.dataset + "@" + s.name; }
        for (const t of tasks) if (t.dataset === cut(from)) t.dataset = cut(to);
      });
      case "vm-delete": return job(verb, v.domain, [], () => { vms = vms.filter((x) => x !== v); });
      default: return job(verb, v.domain, []); // trim, restart-guest, guest-password, ssh-keys, zvol-destroy
    }
  }

  function create(o) {
    const id = Math.max(0, ...vms.map((v) => v.id)) + 1;
    const src = o.cloneOf && vms.find((v) => v.id === o.cloneOf);
    const steps = src ? ["check", "clone", "disk names"] : ["create"];
    if (!src) {
      if (o.iso) steps.push("iso");
      if (o.disk) steps.push("disk");
      if (o.disk && o.disk.image) steps.push("import");
      if (o.nic) steps.push("nic");
      if (o.display) steps.push("display");
      if (o.autostart) steps.push("autostart");
    }
    return job(src ? "clone" : "create", o.name, steps, () => {
      const v = vm(id, o.name, {
        vcpus: src ? src.vcpus : (o.vcpus || 1) * (o.cores || 1) * (o.threads || 1),
        memTotalKiB: src ? src.memTotalKiB : (o.memoryMiB || 2048) * 1024 });
      if (o.disk) {
        v.disks[0].source = "/dev/zvol/" + o.disk.location + "/" + o.disk.zvol;
        v.disks[0].capacityBytes = (o.disk.sizeGiB || 32) * GiB;
      }
      saved[v.domain] = Object.assign({}, v);
      Object.assign(v, DOWN);
      snapshots[v.domain] = [];
      vms.push(v);
    });
  }

  function saveTask(id, b) {
    const old = tasks.find((t) => t.id === id) || { id, state: null };
    const schema = b.namingSchema || (b.freeze ? "pademelon-auto-%Y-%m-%d_%H-%M" : "auto-%Y-%m-%d_%H-%M");
    Object.assign(old, b, { namingSchema: schema, runner: b.freeze ? "pademelon" : b.enabled ? "truenas" : "off",
      vms: vms.filter((v) => zvols(v).some((z) => z === b.dataset || (b.recursive && z.startsWith(b.dataset + "/")))).map((v) => v.domain) });
    if (!tasks.includes(old)) tasks.push(old);
  }

  // --- the sample API ---------------------------------------------------
  const reply = (body, status) => new Response(typeof body === "string" ? body : JSON.stringify(body), { status: status || 200 });
  const refuse = (why) => reply({ error: why }, 400);
  const NO_FILES = "The demo does not move files";
  const wobble = (n, part) => n * (1 - part + Math.random() * 2 * part);

  function answer(method, url, body) {
    const p = url.pathname.split("/").slice(2).map(decodeURIComponent); // the parts after /api
    const route = p.join("/");
    if (p[0] === "vm" && p[1] !== "create") {
      const v = vms.find((x) => x.domain === p[1]);
      if (!v) return reply("not found", 404);
      if (method === "GET") {
        if (p[2] === "snapshots") return reply({ truenas: { connected: true }, snapshots: snapshots[v.domain] || [] });
        if (p[2] === "config") return reply(config(v));
        if (p[2] === "ssh-keys") return reply({ keys: sshKeys });
        if (p[2] === "display") {
          return reply({ display: { protocol: "vnc", port: String(5900 + v.id), password: "sample" }, browser: false,
            browserWhy: "the demo has no real VM", displays: [{ protocol: "vnc", port: 5900 + v.id }], running: v.running });
        }
        if (p[2] === "xml") {
          return reply(`<domain type='kvm'>\n  <name>${v.domain}</name>\n  <memory unit='KiB'>${v.memTotalKiB}</memory>\n` +
            `  <vcpu>${v.vcpus}</vcpu>\n  <devices>\n` + v.disks.map((d) => `    <disk type='block' device='disk'>\n      <source dev='${d.source}'/>\n` +
            `      <target dev='${d.dev}' bus='${d.bus}'/>\n    </disk>\n`).join("") + "  </devices>\n</domain>\n");
        }
      }
      if (p[2] === "snapshot" && p[3]) {
        const s = (snapshots[v.domain] || []).find((x) => x.id === p[3]);
        if (!s) return reply("not found", 404);
        const drop = (keep) => { snapshots[v.domain] = snapshots[v.domain].filter(keep); };
        if (method === "DELETE") return job("delete", v.domain, [], () => drop((x) => x !== s));
        const steps = body.mode === "direct" ? ["rollback"] : ["stop", "verify", "rollback"].concat(body.startAfter ? ["start"] : []);
        return job("restore", v.domain, steps, () => {
          drop((x) => x.dataset !== s.dataset || x.created <= s.created);
          if (body.mode !== "direct" && !body.startAfter && v.running) stop(v);
          if (body.startAfter) start(v);
        });
      }
      return act(v, p[2], body);
    }
    if (p[0] === "tasks" && method === "POST") {
      const id = Number(p[1]);
      if (!id) return job("task-create", "", [], () => saveTask(Math.max(0, ...tasks.map((t) => t.id)) + 1, body));
      if (p[2] === "update") return job("task-update", "", [], () => saveTask(id, body));
      if (p[2] === "delete") return job("task-delete", "", [], () => { tasks = tasks.filter((t) => t.id !== id); });
      return job("task-run", "", [], () => {
        const t = tasks.find((x) => x.id === id);
        if (!t) return;
        t.state = { state: "SUCCESS", when: new Date().toISOString() };
        for (const d of t.vms) {
          for (const z of zvols(vms.find((x) => x.domain === d) || { disks: [] })) {
            if (z === t.dataset || (t.recursive && z.startsWith(t.dataset + "/"))) {
              takeSnapshot(d, z, t.namingSchema.split("%")[0] + stamp(now()));
            }
          }
        }
      });
    }
    switch (route) {
      case "vms": return reply({ connected: true, polled: new Date().toISOString(), pollMs: Math.round(wobble(14, 0.3)),
        vms: vms.map((v) => (v.running ? Object.assign({}, v, {
          cpuPercent: wobble(v.cpuPercent, 0.12), memUsedKiB: wobble(v.memUsedKiB, 0.01),
          nics: v.nics.map((n) => Object.assign({}, n, { rxBytesPs: wobble(n.rxBytesPs, 0.2), txBytesPs: wobble(n.txBytesPs, 0.2) })),
          disks: v.disks.map((d) => Object.assign({}, d, { rdBytesPs: wobble(d.rdBytesPs, 0.2), wrBytesPs: wobble(d.wrBytesPs, 0.2) })),
        }) : v)) });
      case "truenas": return reply({ ready: true, reason: "", error: "", connected: true, version: "TrueNAS-25.10.1", host: "192.168.1.100" });
      case "capabilities": return reply({ actions: true, guest: true, trimSchedule: trim.on ? trim.text : "",
        trimScheduleFields: trim.on ? trim.schedule : null, snapshotAutoRefreshMs: 0 });
      case "datasets": return reply({ datasets: DATASETS });
      case "wizard": return reply({ videoModels: [], isos: ISOS, bridges: ["br0"], diskImages: IMAGES,
        vms: vms.map((v) => ({ id: v.id, name: v.name, disks: zvols(v) })) });
      case "image/virtual-size": return reply({ size: 3 * GiB });
      case "image/downloads": return reply({ jobs: [], allowLan: false });
      case "image/download": return refuse(NO_FILES);
      case "tasks": return reply({ timezone: zone, containerTimezone: zone, tasks, replications });
      case "trim-schedule":
        if (method === "POST") {
          const s = body.schedule;
          trim = Object.assign({}, trim, { on: body.on, schedule: s, text: [s.minute, s.hour, s.dom, s.month, s.dow].join(" ") });
        }
        return reply(trim);
      case "actions": return reply({ jobs });
      case "actions/shutdown-all": {
        const ask = vms.filter((v) => v.running);
        for (const v of ask) job("shutdown", v.domain, [], () => stop(v));
        return reply({ planned: ask.map((v) => v.domain), skipped: [] }, 202);
      }
      case "vm/create": return create(body);
      default: return reply({ authenticated: true }); // the login, the logout and the refresh
    }
  }

  const realFetch = window.fetch.bind(window);
  window.fetch = async function (input, opts) {
    const url = new URL(typeof input === "string" ? input : input.url, location.origin);
    if (!url.pathname.startsWith("/api/")) return realFetch(input, opts);
    let body = {};
    try { body = JSON.parse((opts && opts.body) || "{}"); } catch (e) { /* a request without a body */ }
    return answer((opts && opts.method) || "GET", url, body);
  };

  // The page uploads an image with XMLHttpRequest, to show the progress.
  // The demo refuses the upload before the browser reads the file.
  window.XMLHttpRequest = function () {
    this.upload = {};
    this.open = this.setRequestHeader = this.abort = function () {};
    this.send = function () {
      this.status = 400;
      this.responseText = JSON.stringify({ error: NO_FILES });
      setTimeout(() => this.onload && this.onload(), 0);
    };
  };

  // --- the demo line ----------------------------------------------------
  document.addEventListener("DOMContentLoaded", () => {
    const bar = document.createElement("div");
    bar.id = "demo-bar";
    bar.lang = "en";
    bar.dir = "ltr";
    bar.innerHTML = `<span>This is a demo with sample data. A reload resets it.</span><a href="../">About Pademelon</a>`;
    const css = document.createElement("style");
    css.textContent = `#demo-bar{flex:none;display:flex;flex-wrap:wrap;gap:2px 16px;justify-content:center;align-items:center;` +
      `padding:6px 16px;background:#b9a0e0;color:#2b2438;font-size:.875rem;font-weight:600}` +
      `#demo-bar a{color:inherit;padding:4px 0}#demo-bar a:focus-visible{outline:2px solid #2b2438;outline-offset:2px}`;
    document.head.appendChild(css);
    document.body.insertBefore(bar, document.querySelector(".topbar"));
  });
})();
