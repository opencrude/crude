import datetime


def add(day, count):
    return (datetime.date.fromisoformat(day) + datetime.timedelta(days=count)).isoformat()
