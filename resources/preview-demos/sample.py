def score(rows):
    return sorted(rows, key=lambda row: row["score"], reverse=True)


if __name__ == "__main__":
    print(score([{"name": "Ada", "score": 92}, {"name": "Cara", "score": 98}]))
