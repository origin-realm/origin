# origin-world: task-v1

def advance(frame):
    inflow = 1
    phase = frame["phase"]
    if phase == "initial":
        stored = 0
    else:
        stored = frame["state"]["stored"]
        if phase == "step":
            stored = stored + inflow
    return {
        "state": {"stored": stored},
        "view": {"stored": stored},
        "actions": ["tick"],
        "done": False,
    }
