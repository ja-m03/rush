"""Independent check of final one-seat duel observations. Python 3.9+, stdlib only."""
import json
import sys
from pathlib import Path

def require(condition, message):
    if not condition:
        raise ValueError(message)

def identifier(value):
    return isinstance(value, str) and value.strip() == value and bool(value)

def read_duel(data):
    require(isinstance(data, dict), "object required")
    require(type(data.get("schema")) is int and data["schema"] == 1, "unsupported schema")
    for name in ("runId", "seatId"):
        require(identifier(data.get(name)), "missing " + name)
    require(data.get("source") in ("fixture", "measured"), "source must be fixture or measured")
    buyers = data.get("buyers")
    require(isinstance(buyers, list) and len(buyers) == 2 and all(map(identifier, buyers))
            and len(set(buyers)) == 2, "two distinct intended buyers required")
    replies = data.get("observations")
    require(isinstance(replies, list), "observations array required")
    terminal = {}
    for r in replies:
        require(isinstance(r, dict), "observation object required")
        require(r.get("runId") == data["runId"] and r.get("seatId") == data["seatId"],
                "observation belongs to another run or seat")
        buyer, state, order = r.get("buyerId"), r.get("status"), r.get("orderId")
        require(buyer in buyers, "unexpected buyer")
        require(state in ("confirmed", "unavailable"), "unknown or nonterminal result")
        require(identifier(order) if state == "confirmed" else order is None,
                "inconsistent order ID")
        require(terminal.setdefault(buyer, (state, order)) == (state, order),
                "one buyer received conflicting final outcomes")
    require(len(terminal) == 2, "missing a final buyer observation")
    orders = [order for state, order in terminal.values() if state == "confirmed"]
    require(orders, "no observed winner")
    require(len(orders) == len(set(orders)), "same order given to different buyers")
    return dict(runId=data["runId"], source=data["source"], seatId=data["seatId"],
                distinctOrders=len(orders), repeatedReplies=len(replies)-len(terminal),
                verdict="OVERSOLD" if len(orders) > 1 else "ONE_OBSERVED_WINNER")

def main(argv):
    try:
        require(len(argv) == 1, "usage: python3 check_receipts.py <duel.json>")
        report = read_duel(json.loads(Path(argv[0]).read_text(encoding="utf-8")))
    except (ValueError, OSError) as exc:
        print(json.dumps(dict(verdict="INVALID_OR_INCOMPLETE", error=str(exc))))
        return 2
    print(json.dumps(report, sort_keys=True))
    return 1 if report["verdict"] == "OVERSOLD" else 0

if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
