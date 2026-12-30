"""Recheck Redis observations using server times including the two expiry boundaries."""
from faults import require


def check_ttl(observations, preview=False):
    ids = ("same", "changed")
    phases = {name: [] for name in ids}
    last = {}
    edges = {}
    initial = {}
    for row in observations:
        data = row["observation"]
        key = data["id"]
        current = data["seen_ms"]
        phase = row["event"]
        require(key in ids and row["round"] in (1, 2, 3), "unknown TTL series")
        if key in last:
            require(0 <= current-last[key] <= 15000, "TTL sampling gap")
        last[key] = current
        if phase == "insert":
            require(row["exclusive"], "persistent legacy mode")
            require(not phases[key] or phases[key][-1] == (row["round"]-1, "expired"), "repeat TTL insert")
            if key in edges:
                require(data["before_ms"] >= edges[key]["result_expire_ms"], "premature reuse")
            require(0 <= current-data["before_ms"] <= 4000, "insert timing")
            initial.setdefault(key, data["before_ms"])

            written = data["result_expire_ms"]-172800000
            success = data["job_expire_ms"]-86400000
            require(data["before_ms"] <= written <= success <= current, "default TTL")
            require(data["value"] == ("mint" if key == "changed" and row["round"] == 2 else "tea"), "reuse")
            edges[key] = data
        if phase in ("both", "insert"):
            require(data["job_expire_ms"] == edges[key]["job_expire_ms"] >= current and
                    data["state"] == "done" and data["attempts"] == "1", "done state")
        else:
            require(data["job_expire_ms"] == -2 and current >= edges[key]["job_expire_ms"], "early job loss")
        if phase == "expired":
            require(data["result_expire_ms"] == -2 and current >= edges[key]["result_expire_ms"]
                    and not data["value"], "early result loss")
        else:
            require(data["result_expire_ms"] == edges[key]["result_expire_ms"] >= current and
                    data["value"] == edges[key]["value"], "missing or refreshed result")
        label = (row["round"], phase)
        if not phases[key] or phases[key][-1] != label:
            phases[key].append(label)
    want = [(i, p) for i in (1, 2) for p in ("insert", "both", "result-only", "expired")]+[(3, "insert")]
    if preview:
        want = [(1, "insert"), (1, "both")]
        for key in ids:
            require(key in edges and last[key]-edges[key]["seen_ms"] >= 1790000, "short TTL sample")
    elif initial:
        require(all(last[k]-t >= 96*3600000 for k,t in initial.items()), "incomplete elapsed time")
    require(all(phases[k] == want for k in ids), "incomplete TTL cycles")
    return phases
