"""Answer to the gateway's challenge header "nonce;bits" (gateway/pow.go)."""
import hashlib


def pow_answer(challenge):
    nonce, bits = challenge.split(";")
    limit = 1 << (256 - int(bits))
    n = 0
    while int.from_bytes(hashlib.sha256(f"{nonce}:{n}".encode()).digest(), "big") >= limit:
        n += 1
    return f"fq_pow={nonce}:{n}"
