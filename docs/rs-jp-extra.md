# rs-jp-extra - Kelompok IP Jepang Tambahan

## Deskripsi

`rs-jp-extra` adalah rule-set inline tambahan yang berisi subnet IP Jepang yang perlu ditambahkan secara manual ke kelompok IP Jepang, namun tidak berasal dari sumber geolokasi utama (ipinfo, ip2location, maxmind, dsb).

## Daftar IP

| Subnet | Deskripsi | Tanggal Ditambahkan |
|--------|-----------|---------------------|
| 161.202.140.0/24 | IBM Cloud Tokyo (161.202.140.75) | 2026-12-25 |

## Integrasi dengan Firewall

Rule-set ini digunakan dalam konfigurasi `hysteria.json` untuk:

1. **Blocking Rule UDP :30190 (Eksperimen Tahap 1)**
   - Memblokir probe UDP port 30190 yang keluar dari Jepang ke IP di luar Jepang
   - Logika: Tolak paket UDP :30190 jika tujuan **BUKAN** dalam `(geoip-jp-xgatsby || rs-jp-extra)`
   - Artinya: komunikasi UDP :30190 antar-server Jepang tetap diizinkan

## Format Rule di sing-box

```json
{
    "type": "inline",
    "tag": "rs-jp-extra",
    "rules": [
        {
            "ip_cidr": [
                "161.202.140.0/24"
            ]
        }
    ]
}
```

## Blocking Rule Implementation

```json
{
    "type": "logical",
    "mode": "and",
    "rules": [
        {
            "inbound": ["tun-in"]
        },
        {
            "protocol": "udp"
        },
        {
            "port": [30190]
        },
        {
            "type": "logical",
            "mode": "or",
            "rules": [
                {
                    "rule_set": ["geoip-jp-xgatsby"]
                },
                {
                    "rule_set": ["rs-jp-extra"]
                }
            ],
            "invert": true
        }
    ],
    "action": "reject",
    "method": "drop"
}
```

## Cara Menambahkan IP Baru

1. Edit file `hy2-config/hysteria.json`
2. Tambahkan CIDR ke array `ip_cidr` di rule-set `rs-jp-extra`
3. Update file `data/master/geoip-jp-ipv4-master.csv` dengan entry baru
4. Jalankan rebuild pipeline jika diperlukan

## Versi

- **v1.0** (2026-12-25): Initial release dengan IBM Cloud Tokyo subnet
