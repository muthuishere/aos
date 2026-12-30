// Why is this machine slow? Battery, disk, and the busiest programs, in one read. Changes nothing.
// input: {"top": 5}
const { top = 5 } = input || {}
const read = (op, args) => ops[op](args).catch(e => ({ error: e.message }))
const [battery, disk, cpu, memory] = await Promise.all([
  read("battery-status", {}),
  read("disk-usage", {}),
  read("process-list", { sort: "cpu", top }),
  read("process-list", { sort: "mem", top }),
])
;({ battery, disk, cpu, memory })
