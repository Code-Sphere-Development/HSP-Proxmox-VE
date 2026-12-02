package main

// resourcesJSON is a /cluster/resources answer of a two-node cluster: two
// nodes (one offline), a VM, a container, a template, a local and a shared
// storage (listed once per node), and an entry of an unknown type.
const resourcesJSON = `{"data":[
 {"id":"node/pve1","type":"node","node":"pve1","status":"online","cpu":0.0523,"maxcpu":8,"mem":4294967296,"maxmem":17179869184,"disk":10737418240,"maxdisk":107374182400,"uptime":86400},
 {"id":"node/pve2","type":"node","node":"pve2","status":"offline"},
 {"id":"qemu/100","type":"qemu","node":"pve1","vmid":100,"name":"web","status":"running","cpu":0.25,"maxcpu":2,"mem":1073741824,"maxmem":2147483648,"disk":0,"maxdisk":34359738368,"uptime":3600,"template":0},
 {"id":"lxc/200","type":"lxc","node":"pve1","vmid":200,"name":"db","status":"stopped","cpu":0,"maxcpu":1,"mem":0,"maxmem":536870912,"disk":1073741824,"maxdisk":8589934592,"uptime":0},
 {"id":"qemu/9000","type":"qemu","node":"pve1","vmid":9000,"name":"tmpl","status":"stopped","template":1,"maxmem":1073741824},
 {"id":"storage/pve1/local","type":"storage","node":"pve1","storage":"local","plugintype":"dir","status":"available","disk":53687091200,"maxdisk":107374182400,"shared":0},
 {"id":"storage/pve1/nas","type":"storage","node":"pve1","storage":"nas","plugintype":"nfs","status":"available","disk":214748364800,"maxdisk":1073741824000,"shared":1},
 {"id":"storage/pve2/nas","type":"storage","node":"pve2","storage":"nas","plugintype":"nfs","status":"unknown","shared":1},
 {"id":"sdn/pve1/localnetwork","type":"sdn","node":"pve1","sdn":"localnetwork","status":"ok"}
]}`
