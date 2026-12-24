import time


def read_sensor():
    """Temperature in °C and humidity in %."""
    return 21.4, 48


while True:
    t, h = read_sensor()
    print(f"{t:.1f} °C, {h} %")
    time.sleep(60)
