"""Read only the three public CORe GRIB2 temperature messages and remap them to 5 degrees."""
import hashlib
import math
import struct
from urllib.request import Request, urlopen

SOURCE = "https://storage.googleapis.com/noaa-nws-ncep-core/grib/month/flx"
SOURCE_ROWS, SOURCE_COLS = 256, 512
ROWS, COLS = 36, 72
EARTH_RADIUS_M = 6_371_008.8


def require(condition, message):
    if not condition:
        raise ValueError(message)


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def fetch_month(year):
    base = f"{SOURCE}/{year}/flx.{year}01"
    with urlopen(f"{base}.idx", timeout=20) as response:
        index = response.read(32_769)
    require(len(index) <= 32_768, "Oversized GRIB index")
    rows = [line.split(":") for line in index.decode("ascii").splitlines()]
    expected = [f"d={year}010100", "TMP", "2 m above ground", "248@3 hour ave(anl),missing=0", "ens mean"]
    matches = [i for i, row in enumerate(rows) if row[2:] == expected]
    require(len(matches) == 1 and matches[0] + 1 < len(rows), "No unique complete January mean")
    i = matches[0]
    start, end = int(rows[i][1]), int(rows[i + 1][1]) - 1
    size = end - start + 1
    require(0 < size <= 262_144, "Unexpected GRIB message size")
    byte_range = f"bytes={start}-{end}"
    url = f"{base}.grb"
    with urlopen(Request(url, headers={"Range": byte_range}), timeout=20) as response:
        require(response.status == 206 and response.headers["Content-Range"].startswith(f"bytes {start}-{end}/"),
                "Server did not honor the exact byte range")
        message = response.read(size + 1)
    require(len(message) == size, "Incorrect GRIB byte count")
    receipt = {"url": url, "range": byte_range, "bytes": size, "sha256": sha256(message),
               "index_url": f"{base}.idx", "index_bytes": len(index), "index_sha256": sha256(index),
               "index_entry": ":".join(rows[i])}
    return decode(message, year), receipt


def unsigned(data):
    return int.from_bytes(data, "big")


def signed_magnitude(data):
    magnitude = unsigned(data[1:]) + ((data[0] & 127) << (8 * (len(data) - 1)))
    return -magnitude if data[0] & 128 else magnitude


class Bits:
    def __init__(self, data):
        self.data = data
        self.position = 0

    def take(self, width):
        end = self.position + width
        first, past_last = self.position // 8, (end + 7) // 8
        require(past_last <= len(self.data), "Truncated GRIB bits")
        self.position = end
        return (unsigned(self.data[first:past_last]) >> (past_last * 8 - end)) & ((1 << width) - 1)

    def align(self):
        self.position = ((self.position + 7) // 8) * 8


def decode(message, year):
    # The archive slices use GRIB2 section templates 3.40, 4.12, 5.3 and 7.3.
    require(message[:4] == b"GRIB" and message[6:8] == b"\x00\x02"
            and unsigned(message[8:16]) == len(message) and message[-4:] == b"7777",
            "Not one complete GRIB2 meteorological message")
    sections = {}
    offset = 16
    while offset < len(message) - 4:
        length = unsigned(message[offset:offset + 4])
        section = message[offset + 4]
        require(length >= 5 and section not in sections, "Unexpected GRIB2 section layout")
        sections[section] = message[offset:offset + length]
        offset += length
    require(offset == len(message) - 4 and tuple(sections) == (1, 3, 4, 5, 6, 7),
            "Wrong GRIB2 section layout")
    identification, grid, product, packing, bitmap, data = sections.values()
    count = SOURCE_ROWS * SOURCE_COLS
    require(len(grid) == 72 and unsigned(grid[6:10]) == count and grid[10:14] == b"\0\0\0\x28"
            and struct.unpack_from(">III", grid, 30) == (SOURCE_COLS, SOURCE_ROWS, 0)
            and grid[42:46] == b"\xff" * 4 and grid[50:54] == b"\0" * 4
            and signed_magnitude(grid[46:50]) == 89_462_947 and signed_magnitude(grid[55:59]) == -89_462_947
            and struct.unpack_from(">III", grid, 59) == (359_296_875, 703_125, 128) and grid[71] == 0,
            "Unexpected source grid or coordinate scanning")
    require(identification[12:19] == struct.pack(">H5B", year, 1, 1, 0, 0, 0)
            and len(product) == 60 and product[7:11] == b"\0\x0c\0\0"
            and product[17:22] == b"\x01\0\0\0\0" and product[22:28] == b"\x67\0\0\0\0\x02"
            and product[34:36] == bytes((0, 80))
            and product[36:43] == struct.pack(">H5B", year, 1, 31, 21, 0, 0)
            and product[43:51] == b"\x01\0\0\0\0\0\x01\x01"
            and struct.unpack_from(">IBI", product, 51) == (741, 1, 3),
            "Unexpected parameter, height, ensemble statistic, or averaging dates")
    require(len(packing) == 49 and unsigned(packing[5:9]) == count and packing[9:11] == b"\0\x03"
            and packing[20:23] == b"\0\x01\0" and packing[47] == 2 and bitmap[5:] == b"\xff",
            "Unexpected packing or missing-value encoding; not filling cells")

    # Undo the group coding and second-order differencing, then return Kelvin.
    width = packing[48]
    require(0 < width <= 4, "Bad GRIB2 extra descriptor width")
    first, second, minimum = [signed_magnitude(data[i:i + width]) for i in range(5, 5 + 3 * width, width)]
    bits = Bits(data[5 + 3 * width:])
    groups = unsigned(packing[31:35])
    require(0 < groups <= count, "Bad GRIB2 group count")
    starts = [bits.take(packing[19]) for _ in range(groups)]
    bits.align()
    widths = [packing[35] + bits.take(packing[36]) for _ in range(groups)]
    bits.align()
    lengths = [unsigned(packing[37:41]) + packing[41] * bits.take(packing[46]) for _ in range(groups)]
    bits.align()
    lengths[-1] = unsigned(packing[42:46])
    require(sum(lengths) == count, "Wrong number of GRIB grid points")
    encoded = [start + bits.take(width)
               for start, width, length in zip(starts, widths, lengths) for _ in range(length)]
    bits.align()
    require(bits.position == len(bits.data) * 8, "Wrong GRIB field boundary")
    # The first two packed slots are unused; Section 7 stores their values separately.
    encoded[:2] = [first, second]
    for i in range(2, len(encoded)):
        encoded[i] += minimum + 2 * encoded[i - 1] - encoded[i - 2]
    reference, = struct.unpack_from(">f", packing, 11)
    binary_scale = signed_magnitude(packing[15:17])
    decimal_multiplier = 10 ** -signed_magnitude(packing[17:19])
    kelvin = [(reference + math.ldexp(value, binary_scale)) * decimal_multiplier for value in encoded]
    require(all(150 <= value <= 400 for value in kelvin), "Invalid absolute temperature; not filling cells")
    return kelvin


def gaussian_weights():
    # Gauss-Legendre quadrature along sin(latitude), ordered south to north.
    positive = []
    for k in range(1, SOURCE_ROWS // 2 + 1):
        x = math.cos(math.pi * (k - 0.25) / (SOURCE_ROWS + 0.5))
        for _ in range(12):
            previous, value = 1, x
            for n in range(2, SOURCE_ROWS + 1):
                previous, value = value, ((2 * n - 1) * x * value - (n - 1) * previous) / n
            derivative = SOURCE_ROWS * (previous - x * value) / (1 - x * x)
            step = value / derivative
            if abs(step) < 1e-15:
                break
            x -= step
        else:
            raise ValueError("Gaussian latitude root did not converge")
        positive.append(2 / ((1 - x * x) * derivative**2))
    return positive + list(reversed(positive))


def overlaps(target_edges, source_intervals):
    result = []
    for low, high in zip(target_edges, target_edges[1:]):
        weights = [(idx, min(high, right) - max(low, left))
                   for idx, (left, right) in enumerate(source_intervals) if right > low and left < high]
        require(math.isclose(math.fsum(weight for _, weight in weights), high - low,
                             rel_tol=0, abs_tol=1e-13), "Incomplete target coverage")
        result.append(weights)
    return result


def grid_weights():
    # Give each source Gaussian latitude a contiguous belt with its quadrature
    # area. Longitude bins extend half a source step on each side of the node.
    gaussian = gaussian_weights()
    normalization = 2 / math.fsum(gaussian)
    edges = [-1 + normalization * math.fsum(gaussian[:i]) for i in range(SOURCE_ROWS)] + [1]
    target = [math.sin(math.radians(-90 + 5 * i)) for i in range(ROWS + 1)]
    lat = overlaps(target, list(zip(edges, edges[1:])))
    pitch = 360 / SOURCE_COLS
    lon = overlaps(list(range(0, 361, 5)),
                   [((i - 0.5) * pitch, (i + 0.5) * pitch) for i in range(SOURCE_COLS + 1)])
    # Index 512 is the east-of-seam half of source longitude 0, not a new cell.
    lon = [[(i % SOURCE_COLS, width / 5) for i, width in row] for row in lon]
    row_width = [north - south for south, north in zip(target, target[1:])]
    areas = [[round(EARTH_RADIUS_M**2 * math.radians(5) * width)] * COLS for width in row_width]
    lat = [[(i, w / width) for i, w in row] for row, width in zip(lat, row_width)]
    return areas, lat, lon


def remap(kelvin, lat, lon):
    zonal = []
    for row in range(SOURCE_ROWS - 1, -1, -1):  # input scans north to south
        start = row * SOURCE_COLS
        zonal.append([math.fsum(kelvin[start + i] * w for i, w in weights) for weights in lon])
    return [[round(1000 * math.fsum(zonal[i][col] * w for i, w in weights)) for col in range(COLS)]
            for weights in lat]
