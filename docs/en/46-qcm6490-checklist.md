> English translation of [the Chinese original](../46-qcm6490-checklist.md). The Chinese text is authoritative; keep both in sync.

# QCM6490 reference phones: checklist for the first board

> For the person or agent on the computer the first QCM6490 board is connected to (a sample of Quectel's SG560D-CE module, fuses not blown, [24](24-sku-framework.md) §9). What the other documents mark **not tried on a phone** (未上真机), **not verified** (未验证), **unverified** (未核实) or answerable only on a board, for the three reference phones (the T9 `ref-t9-qcm6490-4g`, the QWERTY `ref-qwerty-qcm6490-4g`, the flip `ref-flip-qcm6490-4g`), in the order a first board comes up: the debug UART and the module's own bootloader, Kario's ABL, the kernel, the display and keys, the modem, the sound card, QTEE, charging, suspend, NFC, the factory package. Each item says what to run, what to expect, which file the evidence goes into, where to record the result and what not to do. Step one once the system is up the first time is the board probe `phone-boardprobe` (§1.5, 2026-12-18): one run in which each part answers PASS, FAIL or MISSING, then the sections one by one along its answers. Written on 2026-12-14 from this tree's documents and kario-bsp as of 2026-12-13 (published since; this tree pins pin-ba7192f since 2026-12-19); there is no board yet, **no item has been run**, and "Expect" is what the documents predict, not a result. The OnePlus 6T's checklist is [45](45-6t-checklist.md).

## 1. Read first: what you need, how to run, where to record, what not to do

### 1.1 What you need

- The board: an SG560D-CE sample on a carrier (the T9 and the QWERTY share the board file `qcm6490-ref`, the flip has `qcm6490-flip`). The board file's `dtb` is the carrier's own tree since 2026-12-16 (the pinned kario-bsp's drafts, `qcm6490-kario-ref.dtb` and `qcm6490-kario-flip.dtb`, with the SKU's overlay merged in; before, the Fairphone 5's `qcm6490-fairphone-fp5.dtb`), which is not yet checked against a schematic ([24](24-sku-framework.md) §9.12); the regulators and voltages in that tree follow Qualcomm's IDP and the Fairphone 5, not the carrier's schematic. So until that tree is checked against the schematic, do not power a carrier with this image (kario-bsp's machine file says the same; [24](24-sku-framework.md) §9.7 step 4).
- Quectel's papers: the hardware design manual (which pins the debug UART is on, at what level; the storage is UFS, as the catalog says, [24](24-sku-framework.md) §9.2.2), `partition.xml`, the firehose programmer for EDL (`prog_firehose_*.elf`) and the tool that reads and writes partitions, the firmware signed for the module ([24](24-sku-framework.md) §9.7 step 1).
- Firmware: the open image lacks seven files signed for the module (modem, ADSP, CDSP, WPSS, IPA, the GPU's zap shader, Venus: the list of `phone-fwcheck` in [24](24-sku-framework.md) §9.12), and the private layer's `PHONE_QCM6490_FIRMWARE` is **not implemented**. Without the ADSP's there is no battery level, charger or sound, without the modem's no calls, without WPSS's no Wi-Fi. First install Quectel's files into `/lib/firmware/qcom/qcm6490/kario-ref/` with a layer of your own that stays out of git; without the firmware, §6, §7 and §9 are recorded as "no firmware, not run", which is not a failure.
- The image: a bring-up image (the machine's default `PHONE_BRINGUP=1`): the USB console and SSH (`ssh root@172.16.42.1`, root without a password, [39](39-oneplus-6t.md) §7), and a login on the debug UART too. The `kario-qcm6490` machine is in the kario-bsp this tree pins (since pin-21a0a4f of 2026-12-16; pin-ba7192f now), so the build needs no kario-bsp checkout of its own ([24](24-sku-framework.md) §9.12). Building happens on the build host; `make sku` runs `yocto-build` first, then gathers what is flashed into `build/sku/<SKU>/firmware/` (`boot.img`, `super.img`, `vbmeta.img`, `vbmeta_system.img`, `sku.dtb`, the unsigned `abl-unsigned.elf`):

```
make sku WORK=$HOME/yocto/qcm6490-work SKU=ref-t9-qcm6490-4g KARIO_BSP=<a kario-bsp checkout with kario-qcm6490> KASEXTRA=yocto/kas/local-bsp.yml
```

- Keys: "the test key" is this build directory's development keys (`<WORK>/ota-keys/`, made by `yocto/ota-keys.sh`): `vbmeta` is signed with its `avb`, abl-kario builds `avb.pub.pem` into ABL (kario-bsp's `abl-pubkey.py`), `vbmeta_system` is signed with `avb-system`, and the kernel modules with its module key. Another build directory is another set of keys.
- There is no flash script for this board (`fajita-flash.sh` knows only the 6T) and no test kit (`tools/phone-chroot/kario-phone.sh --sku` knows only `oneplus-fajita-t9`, `oneplus-enchilada-t9` and `xiaomi-mido-t9`; using it on the reference phones is **not verified**): everything below is `fastboot` and `ssh` by hand.

### 1.2 How to run, where the evidence goes

Two ways: the debug UART (`ttyMSM0`, 115200, §2.1), and SSH over the USB cable (`ssh root@172.16.42.1`, once the system is up). The shell on the panel is `phone-display.service` (its log: `journalctl -u phone-display`), and the services are units of their own (`phone-displayd`, `phone-audiod`, `phone-telephonyd`, `phone-keystored`…).

One results directory per run, in the repository's `build/` or outside the repository, never committed; each item's "Evidence" below is a file name in that directory:

```
R=build/phone/<SKU>/results/<date>
mkdir -p $R
ssh root@172.16.42.1 '<command>' > $R/<evidence file> 2>&1
```

The UART's log: `picocom -b 115200 --logfile $R/<evidence file> /dev/ttyUSB0` (or the logging of `screen` or `minicom`). Photos and videos go here too, never showing the module's label (it carries the IMEI and the serial number).

### 1.3 Recording the results

- In the sentence each item names, replace **not tried on a phone** (or **not verified**, **unverified**) with the result: `on a <SKU> sample ✓ (date)`, the number measured, or `on a <SKU> sample ✗: what happened`; the 6T's and QEMU's state stays. Change the Chinese and the English in `docs/en/` together (`scripts/docs-en-check.py`). When an item of this checklist has been run, add a sentence with the result and the date to the item as well.
- Write numbers and what was seen, not raw logs; never the serial number, IMEI, ICCID, IMSI, phone number, or Bluetooth and Wi-Fi MAC addresses; where one has to be mentioned, a placeholder such as `<serial>`.
- The board files' `unverified`: take each value confirmed out of that board's file ([24](24-sku-framework.md) §9.7 step 7); the module's values (`partitions.part`, `firmware.files`, `watchdog.*`, `rtc.offset`) once confirmed come out of both `qcm6490-ref` and `qcm6490-flip`, the carrier's values (`wiring.*`, `audio`, `backlight`, `input.lid`…) only out of the board they were confirmed on.
- Times and currents measured go to the owner for the internal verification baseline; the public documents change only the sentences that stated them.

### 1.4 Not to do (each section has its own as well)

- No power on a carrier whose tree has not been checked against the schematic (§1.1).
- Before the backup (§2.3) is made and copied elsewhere, write nothing to the module: no `fastboot flash`, no `erase`, no writes through EDL.
- Leave `persist`, `modemst1`, `modemst2`, `fsg`, `fsc`, `devinfo`, `frp`, `ddr` and `cdt` alone (the `efs` and `misc` rows of the table in [43](43-phone-partitions.md) §8.5): no erasing, no flashing, no `dd` writes; if they really break, write back only §2.3's backup. This machine's rmtfs is writable (kario-bsp's `phone-qcom-rmtfs-writable`): the modem writes `modemst1` and `modemst2` itself, as on Android, so the backup must exist before the first boot with the modem's firmware.
- Blow no fuses: the step in Quectel's or Qualcomm's tools that burns the OEM public key hash, turns secure boot on and the debug port off (the first row of the table in [43](43-phone-partitions.md) §8.6). The sample is wanted unfused; once fused, XBL takes only an ABL signed with that key.
- No `rpmb_client`, no key provisioned into the RPMB (it cannot be undone, §8.4); no meta-qcom `mount-tee-partition` (it formats `persist`).
- Do not lock with "Allow OEM unlocking" off, nor before EDL has been seen to write `abl` back (§3.3).
- Do not call emergency numbers (112, 110, 119, 120) to test; enter a wrong SIM PIN on purpose once at most.
- Put no backup, firmware, TA, key or result into the repository, and give an image with the firmware to no one. The test key is for samples only; the product's keys (in the HSM) never sign a bring-up image.

### 1.5 Step one: `phone-boardprobe` tells in one run what is there

Once Kario is up the first time (§3.2), and before trying item by item from §4 on, run the board probe `phone-boardprobe` once. It checks the running board against this SKU's plan; the plan is `/usr/share/phone/boardprobe.json`, which `tools/sku.py boardprobe <SKU>` writes from the board file (`sku/boards/qcm6490-*.toml`), the panel's and the keypad's files and the overlay ([24](24-sku-framework.md) §3). It checks: whether the device-tree nodes are there and their drivers bound, whether the chips on I2C (the keypad's TCA8418, the sensors, the NFC's SN220) answer, the display, the keys, the modem, the sound card, USB, the battery and charger, the RTC, the watchdog, UFS (and whether its clocks leak), the wakeup sources, and last a 5-second suspend and resume. Each item answers PASS (there, and what it checks is right), FAIL (there, but its driver unbound, stopped, or a wrong value), MISSING (not there at all: no node, no device, no file) or SKIP (nothing to check on this board, or not allowed to), followed by the evidence it read. The probe is in development images only (the packages `phone-fw-boardprobe` and `phone-sku-boardprobe`; user images do not have them and `tools/productcheck.py` refuses them), and it needs root.

- Run: a suspend drops SSH over the USB cable (that is why the development image's `phone-bringup-awake` keeps it awake; while its lock is held the probe does not suspend and that item is SKIP), so the full run goes on the debug UART, writes into `/run`, and the results come back over SSH. The items without the suspend can run over SSH on the USB cable any time (`--no-suspend`). The keys mode is a run of its own, each key pressed once:

```
# on the debug UART
mount -t debugfs none /sys/kernel/debug
systemctl stop phone-bringup-awake
phone-boardprobe --json > /run/boardprobe.json 2> /run/boardprobe.txt; echo $?
systemctl start phone-bringup-awake
# on the computer
ssh root@172.16.42.1 cat /run/boardprobe.json > $R/boardprobe.json
ssh root@172.16.42.1 cat /run/boardprobe.txt > $R/boardprobe.txt
ssh root@172.16.42.1 'phone-boardprobe keys --timeout 2m' > $R/boardprobe-keys.txt
# without the suspend, any time
ssh root@172.16.42.1 'phone-boardprobe --no-suspend --json' > $R/boardprobe-nosuspend.json 2> $R/boardprobe-nosuspend.txt
```

- Expect: the full run takes a dozen seconds or so (the RTC waits 1.1 s, UFS is read 5 times, the suspend 5 s). `boardprobe.txt` is for people, by section; `boardprobe.json` is for the report, and `phone-boardprobe --show $R/boardprobe.json` prints it as text again. Exit code: 0 with no FAIL and no MISSING, 1 with any, 2 for wrong options or a wrong plan. `--no-ask` asks no chip on I2C, `--skip 'dsp.*,modem.qmi'` neither checks nor touches those items, `--suspend-for 10s` sleeps longer. In the keys mode the probe grabs the keys' input devices (the Shell on the screen gets no keys meanwhile, and the power key does not put it to sleep), and each key answers which input device it came from and its TCA8418 row and column; a key not pressed is MISSING, a key code the board file does not have is FAIL (`keys.other`). Without debugfs mounted, `dt.deferred` and `storage.clocks` are SKIP.
- Evidence: `$R/boardprobe.json`, `$R/boardprobe.txt`, `$R/boardprobe-keys.txt`.
- Record in: each item's result where the "Record in" of the section the table below names says (§1.3); the probe's JSON stays out of the repository. Whether the probe itself is right goes into the status at the end of this section.
- Do not: run the full run while someone else uses the board (it suspends once); delete anything from the board file's `unverified` on the probe alone (the "confirms the board file's unverified …" after a PASS item only says which values this item backs up; `backlight` having a device does not make the backlight's voltage right; delete after checking per the sections).

| Item | What it checks | Section |
|---|---|---|
| `dt.tree`, `dt.overlay`, `dt.firmware`, `dt.deferred` | the running tree is this board's, the SKU overlay's label is there, each coprocessor's `firmware-name` matches a file in `/lib/firmware`, no device waits for another | §1.1, §4.1 |
| `part.*` | each part of the board file has a node with its driver bound | each section |
| `i2c.*` | the chips on I2C (keypad, sensors, NFC): the node found by bus and address, the client's driver bound; with no node in the tree or no driver, it asks the chip at that address | §5.2, §11.1 |
| `pmic` | the PMICs on SPMI all bound (this SoC's PMICs are not on I2C) | §9.1 |
| `display.*` | the panel's node and driver, a connected DRM connector with the panel's resolution, the backlight; the flip's outer display | §5.1, §5.4 |
| `keys.*`, `key.*` | the keypad's input device reports each key of the matrix, an input device reports each key to press, the lid switch; in the keys mode each key pressed once | §5.2, §5.4 |
| `modem.*` | the modem's remoteproc running, the QMI services ModemManager needs on QRTR (WDS, DMS, NAS, WMS, VOICE, UIM), DMS answers with the firmware revision | §6.1 |
| `dsp.*` | the remoteprocs of ADSP, CDSP and WPSS running | §7.1, §9.1 |
| `audio.*` | the sound card, the PCMs, the mixer controls the board and UCM set all there | §7.1, §7.2 |
| `usb.*` | the device controller and the UDC, the PHY, host mode possible (role switch) | §1.2, §9.2 |
| `power.*` | the battery's and the charger's power supplies, the pmic_glink clients bound | §9.1 |
| `rtc` | the RTC ticking, with a wake alarm (`wakealarm`) | §9.2, §10.2 |
| `watchdog` | the hardware watchdog on with systemd's timeout | §4.4 |
| `storage`, `storage.clocks` | the UFS host bound with a disk; after 5 reads the enable counts of the UFS clocks and the crystal back where they were (the leak on the 6T, [39](39-oneplus-6t.md) §16.16) | §4.1, §10.1 |
| `nfc`, `nfc.ese` | the NFC device file, the eSE's SPI device | §11.1, §11.4 |
| `led.*`, `sensor.light` | the LEDs, the light sensor on IIO | §5.1, §5.2 |
| `suspend.wakeup` | the RTC, the power key, the keypad and the lid switch can wake | §10.2 |
| `suspend.cycle` | one suspend the RTC wakes: how long it slept, `suspend_stats`, the waking interrupt, the AOSS and CX counts in `qcom_stats` | §10.1 |
| `keys.other` | in the keys mode, no key code outside the board file | §5.2 |

A MISSING or FAIL followed by "a chip answers at 0x28 on i2c-9: it is there" means the chip is there and what lacks is its node in the tree (MISSING) or its driver (FAIL, say the module not loaded): fix the tree or the kernel, the board is fine; only "nothing answers" means looking at its supply, its reset and its soldering. The SN220's driver is an out-of-tree module of kario-bsp's (`nfc_i2c`, §11.1): with the module not loaded `i2c.nfc` answers FAIL, with `9-0028 (no driver)` and whether the chip answers in its evidence. The flip's board file lists the SN220 too, but its tree has no NFC node yet (§11), so on the flip `i2c.nfc` is MISSING for now, and the ask in its evidence tells whether the SN220 is fitted.

Status: the probe itself **not tried on a phone**. Run only on fake boards: the `boardprobe` package's tests and the arm64 `phone-boardprobe --fake --sku <SKU>` under user-mode QEMU, with fake sysfs and device trees made from the plans of the three reference phones (two board files) and of the 6T, and the answers when each part is broken one at a time are in the tests as well. The names and paths on the real board (the TCA8418's input device name, the `qcom_stats` files, the UFS clock names, the pmic_glink auxiliary devices) are whatever the first run shows; where they differ, fix the probe (`boardprobe/`), not the board file.

On the emulator (added 2026-12-19, QEMU **not run yet**): the selftest case "板子探针在开发镜像上" ([13](13-prototype.md), `#part dev`) runs `phone-boardprobe --json --no-suspend` as root on a development image, against the real kernel, sysfs and QEMU's device tree, and wants no FAIL and no MISSING; the next release chain's `make yocto-selftest` (`qemu-t9`, and the runs with `SKU=qemu-flip`, the full keyboard and the GKI kernel) runs it first. The emulator is not suspended (its RTC wakes it, but the resume hangs in QEMU's xHCI, [28](28-battery.md) §5.3): on a virtual board `suspend.cycle` answers SKIP with that reason, and the run without the suspend is all there is. What changed for it is all in the probe and the plan generator, not in the case: QEMU's USB keyboard (`QEMU QEMU USB Keyboard`, hid-generic on the xHCI) reports a PC's codes, where the plan wanted the 9-key pad's `KEY_NUMERIC_*` (512–523), so `keys.codes` would have been MISSING; for an SKU whose keypad is `usb` the plan now wants `sku/keys.toml`'s `[pc]` (the number row, `*` as the keypad's `KEY_KPASTERISK`, `#` as 3 with Shift held, as phone-paint reads them on a US layout, which `tools/sku_test.py` checks), and the probe knows a key typed with Shift. `qemu-flip`'s outer display: QEMU's device tree has no `sku_outer` label, so `display.outer` would have been MISSING; on a virtual board it is found by its DRM driver and its connector's preferred size (as phone-paint finds it), the driver bound to the card's device or to one right under it (6.18's virtio-gpu makes the card on the PCI device, its driver bound to the virtio device under that; 5.10's on the virtio device). `qemu-flip`'s lid is the one the selftest's `lid` step makes with uinput, not there before that step, so the plan no longer lists a virtual board's lid. Under TCG a 1.1 s sleep can take seconds: `rtc` judges the ticking by how long the sleep really took. The fake boards' virtual board is made as QEMU's devices are (virtio on PCI, the i6300ESB, the pl031, two virtio-gpus).

## 2. The debug UART and the module's own bootloader

### 2.1 The debug UART

- Run: connect a USB serial adapter to the module's debug UART as Quectel's manual shows (`uart5`, GPIO 22 and 23, `serial0` in the Fairphone 5's tree and in the carrier's; `ttyMSM0` in the kernel), 115200 8N1. Measure the level first (the module's GPIOs are usually 1.8 V, **unverified**) and use an adapter of the same level. Record from power-on (§1.2): one boot of Quectel's own system first, then every boot of Kario's image (from §3.2 on).
- Expect: Quectel's own system prints on the UART as it boots (the wiring is right); on Kario's image: XBL's and ABL's lines (whether Qualcomm's boot chain prints on this port is **unverified**), the kernel from its first line (the boot image's command line has `console=ttyMSM0,115200`, the machine's `PHONE_ABBOOT_CMDLINE`), initramfs' and systemd's lines, and last a login prompt on `ttyMSM0` (only the bring-up image has it, the machine's `SERIAL_CONSOLES`), root without a password.
- Evidence: `uart-vendor.log` (Quectel's system), `uart-boot.log` (Kario's image; after that one `uart-<step>.log` per step).
- Record in: the sentence "**Not tried on a phone**: there is no board" at the end of [24](24-sku-framework.md) §9.12, with how far the boot got; [24](24-sku-framework.md) §9.7 step 2 (booting a mainline kernel, **not verified**).
- Do not: check the UART with a user image (`make product`, `PHONE_BRINGUP=0`): it has no login there, and no prompt is not a fault; connect a 3.3 V adapter straight to 1.8 V pins.

### 2.2 The module as it came: fuses, slots and partition table

- Run: boot Quectel's own system (what the sample came with; whether it is Android is **unverified**) and enter its fastboot as Quectel's papers say (how is **unverified**). `fastboot getvar all` (where its ABL does not take `all`, one by one: `secure`, `unlocked`, `current-slot`, `slot-count`, `version-bootloader`, `product`); a `getvar partition-size:<name>` for each partition of the board file (the names `python3 tools/sku.py partitions qcm6490-ref` lists) and for `xbl`, `abl`, `devinfo`, `frp`, `misc`, `persist`. On the computer `python3 tools/sku.py check --partition-xml qcm6490-ref <Quectel's partition.xml>` (`qcm6490-flip` for the flip).
- Expect: `secure: no` (fuses not blown); `slot-count: 2`; every partition of the board file there, both A/B halves there, those with a size the same size; `sku.py check` without errors.
- Evidence: `vendor-fastboot.txt` (without the `serialno` line), `partition-check.txt`.
- Record in: [24](24-sku-framework.md) §9.7 step 2 (whether Quectel's ABL wants a signature, whether it unlocks, **not verified**); [43](43-phone-partitions.md) §8.8.3 (`partition.xml`, UFS's LUN layout, **unverified**) and [43](43-phone-partitions.md) §8.8.5 item 7 (the module's fuses); the "Bootloader and partition table" row of the table in [24](24-sku-framework.md) §9.11 (the vendor's rows **unverified**); take `partitions.part` out of the board file's `unverified`. If it says `secure: yes`, stop here and tell the owner: XBL takes only an ABL signed with the key burnt in, and nothing from §3 on can go ahead.
- Do not: run `fastboot flashing unlock`, `flashing unlock_critical`, `oem` commands, `erase` or `flash` on Quectel's ABL; this step only reads.

### 2.3 The backup

- Run: read back through EDL with Quectel's firehose programmer and tool (how to enter EDL and which tool reads are **unverified**: ask Quectel first): each LUN's GPT; both slots' boot chain and firmware partitions (`xbl`, `xbl_config`, `tz`, `hyp`, `aop`, `devcfg`, `abl`, `modem`, `dsp`, `bluetooth`…, as in `partition.xml`); `persist`, `modemst1`, `modemst2`, `fsg`, `fsc`, `devinfo`, `frp`, `misc`, `ddr`, `cdt`. Not `super` or `userdata`. Keep it outside the repository (`~/kario-qcm6490-backup/<the sample's number>/`), `sha256sum * > SHA256SUMS`, and a second copy on another disk.
- Expect: each file the size of its partition; `persist` and `modemst1` read again a while later have the same hashes.
- Evidence: `backup.txt`: partition names, sizes, hashes (no serial number).
- Record in: this is a precondition, with no sentence to change; what it protects are the `efs` and `misc` rows of the table in [43](43-phone-partitions.md) §8.5 (IMEI, RF calibration, the unlock state, written only by the modem, the bootloader and the line).
- Do not: keep a single copy; put the backup in `build/` or the repository; "download" (write) anything with the reading tool.

## 3. Kario's ABL: fastboot, A/B slots, AVB (the test key)

### 3.1 Kario's ABL the first time

- Run: on a board with no fuses blown Qualcomm's test signature is enough ([43](43-phone-partitions.md) §8.8.1); sign `abl-unsigned.elf` into what XBL takes (with the internal `kario-oemsign`'s test key or with Quectel's tool is **unverified**). Write one slot first, and only where both slots' other firmware is the same (compare the hashes of §2.3's `xbl_a`, `xbl_b`, `tz_a`, `tz_b`…): where Quectel's ABL allows it `fastboot flash abl_b <the signed abl>` and `fastboot --set-active=b`, otherwise write only `abl_b` through EDL and make b the active slot (**unverified**). Reboot with the UART recording, hold volume up at power-on for Kario's fastboot (§5.3), then `fastboot getvar kario-shipped`, `getvar version-bootloader`, `getvar unlocked`, `getvar current-slot`.
- Expect: XBL loaded it (what its error looks like on the UART is **unverified**); `getvar kario-shipped` answers (only Kario's ABL knows the variable), `no` (no Kario block in `misc` yet); `unlocked` is what `devinfo` held (whether Quectel's samples come unlocked is **unverified**).
- Evidence: `abl-first.log` (the UART), `abl-getvar.txt`.
- Record in: the "ABL building" row of the table in [43](43-phone-partitions.md) §8.8.4 (what only a board tells: that it boots a mainline kernel on the module), the ABL row of the table in [43](43-phone-partitions.md) §8.8.1 (**not implemented**); [24](24-sku-framework.md) §9.7 step 2 (whether the module's XBL loads the ABL we sign).
- Do not: write both slots' `abl`; when XBL does not load it, before trying another signature, write `abl_b` back from the backup, make a the active slot again and see Quectel's system boot as before.

### 3.2 Flashing this image unlocked, the first boot and the shipped flag

- Run: with Kario's ABL unlocked (`getvar unlocked: yes`; if locked, unlock as in §3.3 first): `fastboot flash boot_b boot.img`, `flash vbmeta_b vbmeta.img`, `flash vbmeta_system_b vbmeta_system.img`, `flash super super.img` (from `build/sku/<SKU>/firmware/`; the names as `tools/sku.py partitions qcm6490-ref` gives them, each measured with `getvar partition-size:<name>` before writing), `fastboot --set-active=b`, `fastboot reboot`, the UART recording. Once up, `cat /proc/cmdline`, `journalctl -b | grep -i factory`, and `fastboot getvar slot-successful:b` (after rebooting into fastboot). Then `fastboot oem kario-ship`, `getvar kario-shipped`, boot again and look at `/proc/cmdline` again.
- Expect: the orange warning, 10 seconds (unlocked). The first boot is factory mode: the command line has `kario.factory=1` (no shipped flag in `misc`), the screen shows only the factory test ([31](31-lock-and-biometrics.md) §13.4); once the factory screen is up the slot is marked good (`slot-successful:b` is `yes`, [43](43-phone-partitions.md) §8.2). After `oem kario-ship`, `kario-shipped: yes`, the command line has no `kario.factory=1` and the Shell comes up as usual. Every item from §4 on is done on boots with the shipped flag written.
- Evidence: `first-boot.log` (the UART), `cmdline.txt` (`/proc/cmdline` of both boots).
- Record in: the "Factory and rescue boots" row of the table in [43](43-phone-partitions.md) §8.2 (ABL's **not implemented**), the "The shipped flag" row of the table in [43](43-phone-partitions.md) §8.6 (**not implemented**); the "Dynamic partitions" row of the table in [43](43-phone-partitions.md) §8.8.4 (what only a board tells: the same on the board).
- Do not: write partitions Kario's table does not have (`dtbo`, `recovery`, `vendor_boot`, [43](43-phone-partitions.md) §8.5); take this board for a real device certificate in factory mode (§12.3).

### 3.3 fastboot's rules: locked and unlocked

- Run: unlocked, try `fastboot getvar all`, `fastboot oem device-info`, `fastboot flashing unlock_critical`. In the system turn on "Settings › More settings › Developer options › Allow OEM unlocking" (the "The unlock rules" row of the table in [43](43-phone-partitions.md) §8.2), back in fastboot: `fastboot flashing lock`. Locked, try one by one: `getvar unlocked`, `getvar all`, `flash boot_b boot.img`, `erase misc`, `boot boot.img`, `set_active a`, `oem device-info`, `flashing get_unlock_ability`; boot, turn "Allow OEM unlocking" off, back in fastboot try `flashing unlock`; turn it on again and try `flashing unlock` (confirming with a key on the phone). Keep every answer.
- Expect: as the rules module (`boot/policy`'s `kbp_fastboot`) has it: locked, only these `getvar`s answer: `version`, `version-bootloader`, `version-baseband`, `product`, `serialno`, `secure`, `unlocked`, `current-slot`, `slot-count`, `slot-successful:*`, `slot-unbootable:*`, `slot-retry-count:*`, `has-slot:*`, `kario-shipped`; locked and unlocked both take `reboot`, `reboot-bootloader`, `flashing get_unlock_ability`, `oem kario-ship`; locked, everything else says `the device is locked`; with the switch off `flashing unlock` says `unlocking is not allowed (Settings, Developer mode, Allow OEM unlocking)`; unlocked, what it does not know (`oem device-info`, `flashing unlock_critical`) says `unknown command`. Locking and unlocking both wipe `userdata` first and keep `state`; if the wipe fails the lock state stays.
- Evidence: `fastboot-rules.txt` (without the `serialno` answer).
- Record in: the "fastboot" and "The unlock rules" rows of the table in [43](43-phone-partitions.md) §8.2; the "fastboot, locked and unlocked" and ""Allow OEM unlocking"" rows of the table in [43](43-phone-partitions.md) §8.8.4 (what only a board tells: ABL on USB doing the same, reading `frp`'s bit).
- Do not: lock with "Allow OEM unlocking" off, or before EDL has been seen to write `abl` and `devinfo` back (§2.3's backup): when a locked board no longer boots a system, only EDL brings it back.

### 3.4 A/B slots: picking the slot, counting tries, falling back

- Run: `fastboot getvar current-slot`, and each slot's `slot-successful:`, `slot-retry-count:`, `slot-unbootable:`; in the system `phone-abslot slots`, `cat /var/lib/slots/boot`. A bad slot: unlocked, `fastboot erase boot_a`, `fastboot --set-active=a`, reboot with the UART recording, and count how often ABL tries a and when it goes back to b; then write `boot_a` back (`flash boot_a boot.img`). Then install an update bundle once as in [45](45-6t-checklist.md) §14.13 (RAUC writes the other slot, switches to it, marks it good).
- Expect: the slots live in `boot_a/b`'s GPT attributes (`slots = "abl"`, RAUC with `rauc-abl`): a slot just written is on trial (`successful: no`, with tries) and is marked good only once it is up and its health check has passed; ABL sees that a does not boot and switches to b, which is marked good ([43](43-phone-partitions.md) §3.3; whether it marks a `unbootable` at once or uses up the tries first, write down); what `phone-abslot` reads is what fastboot says; after the update the new slot boots, and the rollback index is raised only once it is marked good (§3.5).
- Evidence: `slots.txt` (every step's `getvar` and `phone-abslot slots`), `uart-slots.log`.
- Record in: the "Picking the slot, counting tries, falling back" row of the table in [43](43-phone-partitions.md) §8.8.4 (what only a board tells: that ABL really does this), the "Going back when a new system does not come up" row of the table in [43](43-phone-partitions.md) §8.3; [43](43-phone-partitions.md) §3.3 (ABL switching slots this way **unverified**, **not tried on a phone**).
- Do not: break both slots; make the bad slot active before having seen that volume up at power-on reaches fastboot (§5.3).

### 3.5 AVB: the colours and the rollback index under the test key

- Run: first check the key on the computer: `python3 scripts/abl_check.py --built <the directory with LinuxLoader.efi> --key <WORK>/ota-keys/avb.pub.pem` (kario-bsp's script). Boot locked (§3.3): `cat /proc/cmdline`, `dmesg | grep phone-initramfs`, `journalctl -b -u phone-keystored | grep 'boot state'`. Boot once unlocked. Another key: unlocked, write a `vbmeta` from another build directory (another `WORK`, another set of `ota-keys`), lock, boot. The rollback index: boot a build with a higher version and let it be marked good, then, unlocked, write back the one with the lower version, lock, boot (the version is the rollback index, [43](43-phone-partitions.md) §7.1). Optional: write `devinfo` back from §2.3's backup through EDL and see whether the stored rollback index is still there.
- Expect: locked, this build's key: green, no pause, the command line has `androidboot.verifiedbootstate=green` and `androidboot.vbmeta.digest=<hex>`, initramfs prints `phone-initramfs: slot <slot>: vbmeta signed with Kario's AVB key, rollback index …`, keystored prints `boot state: verified-boot:green;vbmeta=<hex>`; unlocked: orange, the warning waits 10 seconds, keystored prints `boot state: unlocked`, the first time also `every app key erased` (it does what unlocking in "Settings › Unlock device" does, [45](45-6t-checklist.md) §14.74); signed with another key: red, power-off after 30 seconds, no kernel started; the lower version: refused. Where the rollback index is stored: whether `VBRwDeviceState` is backed by RPMB or by `devinfo` (written under [43](43-phone-partitions.md) §8.8.1, the first thing to check on a board).
- Evidence: `avb.txt` (each case's colour and the `androidboot.*` of the command line, `uart-avb-<case>.log`).
- Record in: the "AVB trusting Kario's key" row of the table in [43](43-phone-partitions.md) §8.2; the "The verification chain" and "Where the rollback indexes are stored" rows of the table in [43](43-phone-partitions.md) §8.8.4 (what only a board tells: that ABL refuses the same and gives the same colours; whether `VBRwDeviceState` is backed by RPMB, whether the indexes survive a rewrite through EDL).
- Do not: sign a bring-up image with the product's keys; leave the test key's ABL on a board that is to be fused later; keep pressing the power key on red (each boot waits 30 seconds and powers off).

## 4. The kernel and `phone-kernel.inc`'s contract

### 4.1 Which kernel, which tree, which storage

- Run: `uname -r`; `cat /proc/cmdline`; `tr '\0' '\n' < /proc/device-tree/model`; `tr '\0' ' ' < /proc/device-tree/compatible`; `findmnt /`; `dmsetup ls`; `ls /sys/bus/platform/drivers/ | grep -i -e ufs -e sdhci`; `dmesg | grep -i -e 'Machine model' -e ufs -e mmc`; `journalctl -b -k -p warning`.
- Expect: `6.18.54-yocto-standard` (the version pinned today); the command line is the machine's `root=/dev/dm-0 console=ttyMSM0,115200 phone.gui=1 phone.layout=ab` with ABL's `androidboot.slot_suffix=_<slot>`, `androidboot.verifiedbootstate=…`, `androidboot.vbmeta.digest=…`; the device tree is the SKU's merged one (the one the boot image carries, [24](24-sku-framework.md) §9.12), with model and compatible written down (the carrier's tree gives `Kario QCM6490 reference phone` and `kario,qcm6490-ref` on the T9 and the QWERTY, `Kario QCM6490 flip reference phone` and `kario,qcm6490-flip` on the flip); the root is `/dev/dm-0` (`system_<slot>` in `super` through dm-verity); the storage is UFS (as the catalog says, [24](24-sku-framework.md) §9.2.2; write it down if not); ABL boots a version 0 boot image header with one device tree.
- Evidence: `kernel.txt`.
- Record in: the "The device tree" bullet and the closing "**Not tried on a phone**" sentence of [24](24-sku-framework.md) §9.12; [43](43-phone-partitions.md) §8.8.3 (whether the board's storage is UFS), the `boot` row of the table in [43](43-phone-partitions.md) §8.8.1 (which boot image header version is decided on the board, **unverified**).
- Do not: paste `dmesg` into the documents as it is (write what was seen and the numbers).

### 4.2 The contract: what the build checks, what the boot checks

- Run: on the build host `make kernel-contract WORK=$HOME/yocto/qcm6490-work` (`tools/kernel-contract.py built`, against the built `.config`). On the board: `journalctl -u phone-display | grep kernel:` (the Shell's kernel probe); Settings › Sandbox self-check ([17](17-app-sandbox.md) §6); whether rescue mode and the USB console in the initramfs come up (§5.3, [43](43-phone-partitions.md) §8.4: the initramfs loads no modules, so the storage, dm-verity, USB, the display, the inner panel, the backlight and the keys it needs are all built in).
- Expect: the contract with 0 errors (tier 1, [24](24-sku-framework.md) §8.10.2); `kernel: Linux 6.18.54…; 0 protections missing` ([24](24-sku-framework.md) §7.5); every self-check item as expected, the one on talking to the modem, Bluetooth or Wi-Fi directly (such as QRTR) and the one on reading the device's serial number refused (whether ABL's `androidboot.*` end up on the command line or in bootconfig, apps can read neither, [17](17-app-sandbox.md) §2); rescue mode's screen and keys there already in the initramfs.
- Evidence: `kernel-contract.txt` (the build host), `kernel-probe.txt` (the `kernel:` line, the self-check's result).
- Record in: the "Checked:" sentence of [24](24-sku-framework.md) §9.12 (the kernel contract passed on the build, on the board **not tried on a phone**); the table of [17](17-app-sandbox.md) §7 (a row for the QCM6490 reference phones).
- Do not: change the kernel configuration on the board to satisfy the contract: write down what is missing; the change belongs in kario-bsp's `phone-qcm6490.cfg`.

### 4.3 Lockdown and module signatures

- Run: `cat /sys/kernel/security/lockdown`; `/usr/libexec/phone/module-check.sh`; `dmesg | grep Lockdown: | sort | uniq -c`; `lsmod`; `modinfo -F signer qcomtee`.
- Expect: `none [integrity] confidentiality`; `PHONE-MODULES: PASS`; `Lockdown:` only once, for module-check.sh's copy; `lsmod` lists `qcomtee` and the modem's, DSPs', Wi-Fi's and sound card's modules (with the firmware there); the signer is `Kario kernel modules (development)`.
- Evidence: `lockdown.txt`.
- Record in: the "Checked:" sentence of [24](24-sku-framework.md) §9.12 (the module signature check passed on the build, **not tried on a phone**); lockdown in that row of the table of [17](17-app-sandbox.md) §7.
- Do not: pair this boot image with another build directory's `userdata` (the modules' key goes with the build directory, and none would load, [45](45-6t-checklist.md) §14.12); `echo none > /sys/kernel/security/lockdown`.

### 4.4 The watchdog

- Run: `cat /sys/class/watchdog/watchdog0/identity /sys/class/watchdog/watchdog0/timeout`; `ls /sys/bus/platform/devices/ | grep gunyah-wdt`; `journalctl -b | grep -i watchdog`; `systemd-analyze cat-config systemd/system.conf | grep -i watchdog`; `dmesg | grep -i -e wdt -e gunyah`. With a `watchdog0`, also: `sysctl kernel.panic=0` (no restart after a panic), `echo c > /proc/sysrq-trigger`, and count until the phone resets; after a suspend and a wake-up, once more.
- Expect: `Gunyah Watchdog`, `30`; systemd uses `/dev/watchdog0` (`'Gunyah Watchdog'`, a hardware timeout of 30 s) and, for the board's `pretimeout`, logs one `failed to read pretimeout governor` (Gunyah's watchdog has no pre-timeout, [28](28-battery.md) §7), and no `Failed to open any watchdog device`; the configuration holds `50-phone-watchdog.conf` from the board's `[watchdog]` (`runtime = "30s"`…); after the panic the phone resets within 30 s, after a suspend and wake-up too (kario-bsp's patch 0009). No `gunyah-wdt`: the hypervisor did not answer with Gunyah's UUID (or a watchdog node is enabled), and qcom_scm created nothing; `gunyah-wdt` but no `watchdog0`: Gunyah has no watchdog service (the driver's probe gives up with `-ENODEV`). In both, systemd runs as usual and logs `Failed to open any watchdog device before the initial transaction completed` at boot.
- Evidence: `watchdog.txt`.
- Record in: the "Watchdog" row of the table in [24](24-sku-framework.md) §9.3; with a device and the reset seen, take `watchdog.runtime` off the board file's `unverified`, and keep `watchdog.reboot` (seen only in a reboot that hangs) and `watchdog.pretimeout` (until it is settled whether Gunyah's or qcom_wdt); with no device keep all three, write down which case above it is, and ask Quectel.
- Do not: change Gunyah's or the boot chain's configuration to get a watchdog; `echo c > /proc/sysrq-trigger` on a phone holding data (whatever is not yet written to storage is lost).

## 5. The display and keys (each phone)

### 5.1 The inner display and backlight (the same panel on all three)

- Run: `cat /sys/class/drm/card*-*/modes`; `ls /sys/class/drm/`; `dmesg | grep -i -e dsi -e dpu -e st7701`; `journalctl -u phone-displayd | grep 'panel '`; `cat /sys/class/backlight/backlight/{brightness,max_brightness}`; change the brightness in Settings › Display and brightness, the power key to turn the screen off and on. A photo of the Shell on the panel for each phone.
- Expect: one DSI connector with a single mode, 480x640; the panel driver is ST7701 (`densitron,dmt028vghmcmi-1a`); the T9 and the flip draw upright at 480×640, the QWERTY's panel is mounted sideways, the Shell draws 640×480 and the renderer turns it 90° (the SKU's `rotate = 90`); the backlight follows the brightness, and with the screen off the panel and the backlight are both off.
- Evidence: `display.txt`, `display-<SKU>.jpg`.
- Record in: the "Display controller" and "Panel backlight" rows of the table in [24](24-sku-framework.md) §9.3 (**not tried on a phone**, **not verified**); the "Wiring" row of the table in [24](24-sku-framework.md) §9.4 (the panel's reset GPIO 44, VCC, IOVCC, **not verified**); for the flip also the "Inner display" row of the table in [24](24-sku-framework.md) §9.10.2; take `backlight`, `wiring.panel_vcc`, `wiring.panel_iovcc` out of the board file's `unverified`.
- Do not: try other panel voltages when the screen stays dark (check the schematic first, §1.1).

### 5.2 The keypad, the power key and the volume keys (each phone's keypad file)

- Run: `cat /proc/bus/input/devices`; `journalctl -b -u phone-display | grep 'phone-shell: input:'`; press every key of the SKU's keypad file (the T9's `sku/keypads/t9-v1.toml`, the QWERTY's `qwerty-v1.toml`, the flip's `t9-fp-v1.toml`) and see that the Shell does the right thing (the keys of [24](24-sku-framework.md) §7.4); long presses held for 600 ms; the QWERTY's Fn layer, Fn + Sym as Ctrl; the power key (a short press turns the screen on and off, held it is the power menu), volume down, volume up; whether the keyboard backlight (`white:kbd_backlight`) and the notification light (`white:status`, not on the flip) under `/sys/class/leds/` light.
- Expect: the TCA8418 probed on i2c9 at 0x34 with its interrupt on GPIO 77; every key right, 5×5 on the T9, 8×8 on the QWERTY; the power key and volume down are PMK8350's (a `pm8941_pwrkey` sort of device), volume up is `gpio-keys`; the keyboard backlight lights with key presses.
- Evidence: `keys.txt` (the input devices, each key right or not).
- Record in: the "Keypad" and "Wiring" rows of the table in [24](24-sku-framework.md) §9.4 (the interrupt on GPIO 77 **not verified**); the "Power key, volume down", "Volume up" and "Notification light, keyboard backlight" rows of the table in [24](24-sku-framework.md) §9.3 (**not verified**); take `wiring.keypad_irq`, `keyboard_backlight`, `leds.notify` (which the flip's file does not have) out of the board file's `unverified`.
- Do not: take a Bluetooth or USB keyboard's results for the board's keypad (the only way on the 6T, [45](45-6t-checklist.md) §14.11).

### 5.3 Keys held at power-on, ABL's and rescue mode's screens (each phone)

- Run: power on holding volume up, power on holding volume down; from the system `kario device -to root@172.16.42.1 reboot bootloader`, `reboot recovery`; boot unlocked and look at the orange warning, boot locked and see whether there is a screen at all; a video of each of the three. In rescue mode, press the keys its screen names.
- Expect: volume up gives fastboot; volume down gives rescue mode (ABL replaces recovery with `kario.rescue=1`, [43](43-phone-partitions.md) §8.4); volume down is the PMIC's RESIN, which ABL reads; volume up is on a TLMM GPIO, and whether XBL's key driver knows it is **unverified**; ABL cannot read the T9's and QWERTY's keypads. ABL's screens are on the inner panel through the display driver in XBL, and whether the module's firmware knows this panel is **unverified** (if not, the warnings and the unlock confirmation are not seen); on the QWERTY the text is sideways. Rescue mode: the inner panel's VT, 480×640; on the QWERTY sideways too (`fbcon=rotate:1` **not implemented**); on the flip with the lid shut the outer display says nothing.
- Evidence: `abl-screen.txt` (what each phone showed in each case), `abl-screen-<SKU>.mp4`.
- Record in: the table of [24](24-sku-framework.md) §9.11 (all **not implemented**, **not tried on a phone**; the keys' and screens' **unverified**); the "Rebooting into rescue" row of the table in [43](43-phone-partitions.md) §8.8.4 (that ABL reads the PMIC's reason).
- Do not: do anything that needs a key confirmation on a locked board while ABL's screen cannot be seen (the unlock confirmation is not seen).

### 5.4 The flip: the lid switch and the outer display

- Run: `zcat /proc/config.gz | grep -E 'SHARP_MEMORY|QCOM_GENI|CONFIG_PWM=|LEDS_QCOM_LPG|KEYBOARD_GPIO'` (or the image's kernel `.config`); `cat /proc/bus/input/devices | grep -A4 Lid`; open and shut the lid a few times, `journalctl -b -u phone-display | grep -iE 'lid|outer display'`; with the lid shut press keypad keys, the power key, the volume keys, and shut the lid during an incoming call; ring the phone with the lid shut and open it, shut it on a call at the earpiece, then on one on the speaker; `ls /sys/class/drm/`, `cat /sys/class/drm/card*/device/uevent | grep DRIVER`, and which card the renderer opened (`/run/phone/gui.log`); `ls -l /sys/bus/spi/devices/*/driver`, `cat /sys/kernel/debug/pwm`, `cat /proc/fb`, and watch the outer display while the phone boots; the outer display's EXTCOMIN on an oscilloscope, awake and suspended; an hour asleep with the lid shut, then `journalctl -b -u phone-display | grep -E 'short wakes|not drawn'`, and the same hour with the lid open.
- Expect: the kernel has every option `sku.py check` asks of the machine ([24](24-sku-framework.md) §9.10.13 item 4), built in or as modules. The `Lid` gpio-keys reports `SW_LID` (GPIO 90, low with the magnet near); shutting: the inner display goes off and locks, a ringing call is silenced, the keypad matrix's keys are dropped, the power and volume keys still count; opening: the screen on, the keypad lock lifted where there is no PIN (the list in [24](24-sku-framework.md) §9.10.8). With "Open to answer" and "Close to end call" on (the defaults, [19](19-core-apps.md) §5.5), opening answers a call that started ringing with the lid shut, shutting ends the call at the earpiece and not the one on the speaker. Two DRM devices, msm and `sharp_memory_display`, either of which may be card0; phone-paint today opens the first with a connected screen and may open the outer one ([24](24-sku-framework.md) §9.10.11): write down which. The SPI device of `sharp,ls013b7dh05` bound to its driver; the PWM in use by it, enabled, its period about 15.6 ms (64.1 Hz), and still running suspended (the driver turns it on at its probe and off only at its removal); no console text on the outer display at boot (`/proc/fb` may list it: fbdev emulation; fbcon on it is a fault, [24](24-sku-framework.md) §9.10.14). The Shell's log says `outer display: idle` (or `ring`, `call`, `alarm`) when the lid shuts and `outer display: off` when it opens; asleep with the lid shut, about 60 short wakes an hour, none with it open. The renderer draws nothing on the outer display yet (**not implemented**, [24](24-sku-framework.md) §9.10.14), though the Shell sends it frames.
- Evidence: `lid.txt` (the lid's events, the call answered and ended), `outer.txt` (the kernel options, the cards' order, which one the renderer opened, the SPI driver bound, `/sys/kernel/debug/pwm`, `/proc/fb`, the frequency measured awake and suspended), `outer-sleep.txt` (the two hours' logs).
- Record in: the status of [24](24-sku-framework.md) §9.10.8 and §9.10.14 (**not tried on a phone**); the "Lid switch", "Outer display" and "LPG" rows of the table in [24](24-sku-framework.md) §9.10.2; the first bullet of [24](24-sku-framework.md) §9.10.11 (what happened if it opened the outer one); §9.10.13 item 4 (the kernel options found); §9.10.10's minute row (the short wakes counted); take `input.lid`, `wiring.lid_gpio`, `wiring.outer_enable`, `wiring.outer_vcom` (each one confirmed) out of the board file's `unverified`.
- Do not: take the blank outer display for a fault (the renderer does not draw it yet); turn the outer display's CRTC off by hand (`modetest` on its card): the driver clears the panel then; measure what a minute wake costs before the renderer draws the panel (until then no SPI frame goes out, and the cost comes out low).

## 6. The modem and the SIM card

### 6.1 The modem up, ModemManager seeing it

- Run: the modem's firmware (§1.1) and the EFS backup (§2.3) are needed. `for r in /sys/class/remoteproc/remoteproc*; do echo $r $(cat $r/name $r/state); done`; `systemctl status rmtfs tqftpserv phone-qcom-uim ModemManager phone-telephonyd`; `mmcli -L`, `mmcli -m 0`; `ip link`; `journalctl -u phone-telephonyd | grep -i contract`.
- Expect: the modem's remoteproc (`remoteproc@4080000`) is `running`; rmtfs writable (`-P -s`); `mmcli -L` lists one modem over QRTR; the IPA's interface is there (an `rmnet_ipa0` sort of name); telephonyd on the `modemmanager` backend, with no `breaks the Modem contract` ([24](24-sku-framework.md) §8.8).
- Evidence: `modem.txt` (without the IMEI, ICCID, IMSI, phone number).
- Record in: the "Modem and its GNSS" and "Mobile data" rows of the table in [24](24-sku-framework.md) §9.3 (**not verified**); [24](24-sku-framework.md) §9.7 step 1 (the modem firmware signed for the module).
- Do not: start the modem without the EFS backup (rmtfs is writable, §1.4); load PDC configurations into the modem.

### 6.2 The SIM card, registration, calls, SMS, mobile data

- Run: with a SIM card in, in the Shell on the panel, the way of [45](45-6t-checklist.md) §14.6 (the same ModemManager backend): register on the network, call a second phone and take its call, send and receive SMS, mobile data on (`ping` an address, open a web page), VoLTE (81voltd), location (ModemManager's GNSS). Try each carrier there is a SIM of (China Mobile, China Unicom, China Telecom, China Broadnet); during each call write down `mmcli -m 0`'s `access tech` and `ue mode of operation` and the CS line of `qmicli -d qrtr://0 --nas-get-serving-system` (read as in [45](45-6t-checklist.md) §14.20). The call's sound is §7.3.
- Expect: as in [45](45-6t-checklist.md) §14.6; VoLTE registered (the board's `ims = "81voltd"`); a position found (`gnss = "modemmanager"`). -CE has no GSM ([24](24-sku-framework.md) §9.2.3): [45](45-6t-checklist.md) §14.6's "without VoLTE a Chinese carrier needs a 2G or 3G voice network for calls" does not hold here, and with IMS not registered no carrier's SIM can make a call (China Mobile's neither; when calls fail, look at the IMS registration as in [45](45-6t-checklist.md) §14.21); `access tech` is never `gsm`.
- Evidence: `calls.txt` (each item ✓ or ✗ and what happened, the carrier, the radio technology, the IMS registration).
- Record in: the "Modem and its GNSS" and "Mobile data" rows of the table in [24](24-sku-framework.md) §9.3; take `ims` and `gnss` out of the board file's `unverified`.
- Do not: call emergency numbers (on -CE an emergency call goes only as an IMS emergency call or over WCDMA, [24](24-sku-framework.md) §9.2.3: whether it goes through is for a lab with a network simulator to try, **not verified**); enter a wrong PIN more than once.

## 7. The sound card

### 7.1 Which card and PCMs, which kind of ADSP firmware

- Run: the ADSP's firmware is needed (§1.1). `cat /proc/asound/cards`; `cat /proc/asound/pcm`; `aplay -l`, `arecord -l`; `tr '\0' '\n' < /proc/device-tree/sound/model`; `ls /sys/bus/aprbus/devices/`; `dmesg | grep -i -e asoc -e apr -e q6 -e wcd -e 'no backend' -e adsp`.
- Expect: the ADSP's remoteproc (`remoteproc@3700000`) is `running`; the device tree's APR services (q6core, q6afe, q6asm, q6adm) all probed, with no APR errors of an ADSP not answering: the ADSP's firmware is Android's kind (APR). When they do not probe, the firmware may be GPR (AudioReach) only: write down what happened and ask Quectel ([24](24-sku-framework.md) §9.13.4 item 1). Card 0 is `Kario QCM6490` (the carrier's tree, the `fairphone,fp5-sndcard` driver, the `model` being this board's), PCM 0 MultiMedia1 (the loudspeaker), 1 MultiMedia2 (the microphone), 2 MultiMedia3 (the earpiece), 3 `VoiceMMode1` (q6voiced's `hw:0,3`); the flip's card has the same four PCMs but the loudspeaker as its only back end ([24](24-sku-framework.md) §9.13.4 item 2). Write down which card and which PCMs there really are.
- Evidence: `sound-card.txt`.
- Record in: the status at the start of [24](24-sku-framework.md) §9.13 (every control and path **not tried on a phone**; which ADSP firmware **unverified**) and [24](24-sku-framework.md) §9.13.4 item 1; the "Sound card" row of the table in [24](24-sku-framework.md) §9.3.
- Do not: go on to calls before APR or GPR is clear (with GPR only the way is [24](24-sku-framework.md) §9.13.5, **not implemented**).

### 7.2 The UCM profile and phone-audiod's set-up: playback, capture

- Run: `alsaucm -c hw:0 list _verbs`; `alsaucm -c hw:0 list _devices/HiFi`; `systemctl status phone-audiod`; `journalctl -u phone-audiod`; `cat /run/phone/audiod-ucm.json`; `aplay -D plughw:0,0 <wav file>` (the loudspeaker); `arecord -D plughw:0,1 -f S16_LE -r 48000 -d 5 /tmp/mic.wav` and play it back; key sounds, the ringtone, the music app.
- Expect: the profile is `Kario/qcm6490/qcm6490.conf`: the verbs `HiFi` (`Speaker`, `Mic1`) and `Voice Call` (`Earpiece`, `Speaker1`, `Mic`); audiod, at its first start after boot, ran the boot sequence and set `HiFi` + `Speaker` (the board's `[audio]`); at that first start it also passes through `Voice Call`: on the candybars it should be set; the flip's carrier tree has no RX macro or WCD9370, so there it stops at the first missing control, logged, media unaffected ([24](24-sku-framework.md) §9.13.4 item 2); the loudspeaker (MAX98357A, PRIMARY MI2S) sounds, and the microphone (WCD9370's ADC1) records on the candybars; the flip has none (`Mic1` cannot be set).
- Evidence: `sound-ucm.txt` (verbs, devices, which control audiod's log stopped at, what playback and capture sounded like).
- Record in: [24](24-sku-framework.md) §9.13.4 item 6 (**not tried on a phone**); the "Codec and headphone jack" and "Loudspeaker amplifier" rows of the table in [24](24-sku-framework.md) §9.3; take `audio` out of the board file's `unverified` (once all of it is confirmed).
- Do not: go on testing after changing the card by hand with `alsaucm` or `amixer` without putting it back (restart phone-audiod); listen to the earpiece at full volume against the ear.

### 7.3 q6voiced and the call's sound

- Run: `systemctl status q6voiced`; `journalctl -u q6voiced`; call a second phone (§6.2): answer, speaker on, mute, hang up, and at each step `cat /run/phone/audiod-ucm.json`, `journalctl -u phone-audiod | grep 'call routing'`.
- Expect: the T9 and the QWERTY: the kernel has q6voice and the carrier's tree has `VoiceMMode1` ([24](24-sku-framework.md) §9.13.4 item 3); try the earpiece, the speaker, mute and the call volume the way of [45](45-6t-checklist.md) §14.5, §14.20. The flip: its carrier tree has no WCD9370, so `Voice Call` stops at the first missing control (audiod logs it), the call connects without sound and after hanging up media work as before ([24](24-sku-framework.md) §9.13.4 item 2). Where q6voiced cannot open `hw:0,3`, write its log down.
- Evidence: `q6voiced.txt`.
- Record in: [24](24-sku-framework.md) §9.13.4 items 4 and 6; the "Sound card" row of the table in [24](24-sku-framework.md) §9.3 (the call's sound **not implemented**).
- Do not: record the flip's silent call as a new problem (it is expected, until the flip's schematic and the WCD9370 in its carrier tree).

## 8. QTEE

What this section uses is in kario-bsp as of 2026-12-13 (qcomtee's kernel configuration, minkipc, `qtee-smoke`; in pin-21a0a4f, which this tree pins, §1.1).

### 8.1 qcomtee on tee0 or tee1

- Run: `dmesg | grep -i -e qcomtee -e qcom_scm -e tzmem -e optee`; `ls -l /dev/tee* /dev/teepriv*`; `for d in /sys/class/tee/*; do echo $d $(readlink -f $d/device); done`; `lsmod | grep qcomtee`.
- Expect: no errors; `qcomtee` loaded and `/dev/tee0` its own. The kernel configuration has `CONFIG_OPTEE=y` from defconfig: the carrier's tree (as the Fairphone 5's) has no OP-TEE node, so it registers no device; if the firmware let OP-TEE register first, qcomtee would be `tee1` while minkipc's unit binds to `dev-tee0.device`: write it down, kario-bsp has to change. No `/dev/tee0`: QTEE answered no object invocation (`qcom_scm` says so) or qcomtee failed.
- Evidence: `tee.txt`.
- Record in: the "Boot state handed to the TEE" row of the table in [43](43-phone-partitions.md) §8.2 (mainline 6.18's `qcomtee` driver **unverified**); the `TEEC_InitializeContext` row of the table in [31](31-lock-and-biometrics.md) §12.7 (whether QTEE through libqcomtee offers the GP client API **not verified**).
- Do not: when qcomtee is on `tee1`, bend the unit by hand to fit and go on recording results (write down what is there; the change goes into kario-bsp).

### 8.2 The shared memory bridge broke nothing else

- Run: `systemctl status rmtfs`; `mmcli -L`; `ip link show wlan0`; `dmesg | grep -i -e shmbridge -e tzmem`.
- Expect: rmtfs, the modem and Wi-Fi come up as they would without qcomtee (`CONFIG_QCOM_TZMEM_MODE_SHMBRIDGE` changes how all of the kernel's buffers for TrustZone are shared). If they do not, the way back is `CONFIG_QCOM_TZMEM_MODE_GENERIC=y` without qcomtee (a kario-bsp change).
- Evidence: `tee-bridge.txt`.
- Record in: the "Boot state handed to the TEE" row of the table in [43](43-phone-partitions.md) §8.2; the "Modem and its GNSS" and "Wi-Fi" rows of the table in [24](24-sku-framework.md) §9.3 (if broken, say it was the bridge).
- Do not: keep testing other things while the bridge has broken the modem (test again with a `GENERIC` kernel).

### 8.3 qtee_supplicant started

- Run: `systemctl status qteesupplicant sfsconfig`; `journalctl -u qteesupplicant`; `systemd-analyze critical-chain phone-keystored.service`; `ls /var/lib/tee /var/lib/qtee_supplicant`.
- Expect: both active, `qtee_supplicant`'s listeners registered; when both start together `phone-keystored` comes after `qteesupplicant` (its drop-in's `Before=phone-keystored.service`); the directories on `userdata`.
- Evidence: `tee-supplicant.txt`.
- Record in: the `TEEC_InitializeContext` row of the table in [31](31-lock-and-biometrics.md) §12.7; the "The boot state reaching attestation" row of the table in [43](43-phone-partitions.md) §8.8.4 (through the TEE, **unverified**).
- Do not: make `qteesupplicant` start with `multi-user.target` (starting with `/dev/tee0` is on purpose).

### 8.4 qtee-smoke and deeper tests

- Run: the TAs are in no image; installing Qualcomm's test-signed TAs accepts their licence (kario-bsp's README, "The test-signed TAs"), and whether to install them waits for the owner's decision. If installed: as that section says, take `ta/qcm6490/` from minkipc `v1.2.10` (`d60a85d90776ecb3badeff2598974e46212d231b`), `mkdir -p /var/lib/qtee-tas/qcm6490`, copy them there, `mount --bind /var/lib/qtee-tas /lib/qtee-tas`. `qtee-smoke` is in no image either: the package `bitbake qtee-smoke` makes, or an image of your own with `IMAGE_INSTALL:append = " qtee-smoke"`; run `qtee-smoke; echo exit=$?`. Deeper: `minkipc-tests`' `smcinvoke_client` (with `tzecotestapp`), `gp_test_client`, `xtest_qtee`. Reboot, mount the TAs again, run `qtee-smoke` again.
- Expect: `qtee-smoke` prints that the PKCS#11 TA answered, with its version (OP-TEE's TA says 0.1.0), and `exit=0`; 3 is no context (no `/dev/tee0`), 4 no session (the TA not found, or refused), 5 the TA not answering as OP-TEE's pkcs11 TA does. After the reboot what QTEE wrote under `/var/lib/tee` and `/var/lib/qtee_supplicant` is still there, and `qtee-smoke` passes again.
- Evidence: `qtee-smoke.txt` (the output and exit status, the test programs' results).
- Record in: the `TEEC_InitializeContext` row of the table in [31](31-lock-and-biometrics.md) §12.7 (the GP client API **not verified**: `gp_test_client`'s result); the "The boot state reaching attestation" row of the table in [43](43-phone-partitions.md) §8.8.4.
- Do not: `rpmb_client` (it provisions the RPMB key and erases the RPMB; a test key once provisioned cannot be changed); copy the TAs into an image or the repository.

## 9. The charger and battery

### 9.1 battmgr's three supplies, and before the ADSP is up

- Run: the ADSP's firmware is needed (§1.1). `ls /sys/class/power_supply/`; `journalctl -b -k -o short-monotonic | grep -i -e adsp -e battmgr -e pmic_glink`; `cat /sys/class/power_supply/qcom-battmgr-bat/{capacity,status,present,health,current_now,voltage_now,temp}`; `journalctl -b | grep -e 'the battery does not answer yet' -e 'the battery answers'`.
- Expect: three, `qcom-battmgr-bat`, `qcom-battmgr-usb`, `qcom-battmgr-wls`, and no AC; until the ADSP's battery service is up every property answers `EAGAIN`: write down how many seconds pass from the ADSP's start to the first answer; the level, voltage and temperature sensible.
- Evidence: `battery.txt` (each property's value, the times of the ADSP's start and of the first answer).
- Record in: "The QCM6490 phones" in [28](28-battery.md) §10 (seconds after the ADSP starts, **not tried on a phone**); the "Charging, fuel gauge, USB-C" row of the table in [24](24-sku-framework.md) §9.3 (**not verified**).
- Do not: install the 6T's `phone-qcom-charger` (it would hold the ADSP back too, [28](28-battery.md) §10).

### 9.2 Kinds of charger, plugging in and out, the sign, the RTC

- Run: plug in one at a time: a USB PD charger, a plain dedicated charger, a computer's port, an Apple charger; with each, `cat /sys/class/power_supply/qcom-battmgr-usb/{online,usb_type,current_max}` and the battery's `status` and `current_now`; plug in and out while suspended with the screen off (§10's suspend has to work first), and see whether the phone wakes and the status bar shows the bolt. The RTC: `cat /sys/class/rtc/rtc0/since_epoch`, `date`, again after a power cycle, `journalctl -b | grep -i rtc`.
- Run, the charger's wake (added 2026-12-18, kario-bsp's kernel patch 0013, "The charger's wake" in [28](28-battery.md) §13.2 "The QCM6490's power path"; **not tried on a phone**): `cat /sys/bus/auxiliary/devices/pmic_glink.power-supply.0/power/wakeup`; in charger mode (§9.3, on the UART) `journalctl -b -u phone-charger | grep sleep:`, then pull the charger out once it has suspended with the screen off, and write down how many seconds it took to wake and whether it powered off 3 s later; with the system up, stop `phone-bringup-awake` as in §10.1, turn the screen off and let it suspend, then plug a charger in and pull it out ten times each, each time after it has gone back to sleep (`sleep: mem until …`), `journalctl -b | grep 'sleep: woke after'`, and write down how many seconds each plug or unplug took to wake it.
- Expect: the bracketed entry of `usb_type` in turn `PD`, `DCP`, `SDP` or `CDP`, `BrickID` (Apple's counts as a dedicated charger); `status` `Charging` while charging; write down `current_now`'s sign; write down whether plugging in or out wakes a suspended phone (if not, the RTC's wake every 10 minutes still sees it). The RTC is read-only, Kario keeps an offset, and the time is right after a reboot.
- Expect, from the source (**inferred**): `power/wakeup` reads `enabled`; charger mode's log line is `sleep: … woken by the power key, the RTC every 10m0s and the chargers qcom-battmgr-usb qcom-battmgr-wls`, and an unplug while suspended wakes it within seconds and it powers off 3 s later, without waiting for the RTC's 10 minutes; each of the twenty plugs and unplugs wakes the phone within seconds, and the Shell's `sleep: woke after …` line names `pmic_glink.power-supply.0` among its wake-up sources. A kernel without 0013 has no such `power/wakeup`, the log line has no `and the chargers …`, and a plug or unplug is seen only at the next wake; what to check when it does not wake: §10.2.
- Evidence: `chargers.txt`, `rtc.txt`, `charger-wake.txt` (`power/wakeup`, charger mode's line, each plug's and unplug's delay and its `sleep: woke after` line).
- Record in: the end of "The QCM6490 phones" in [28](28-battery.md) §10 (whether plugging wakes it, `current_now`'s sign, **not tried on a phone**); "The charger's wake" in [28](28-battery.md) §13.2 "The QCM6490's power path" and the two charger mode items of §10's "Not done" (an unplug waking charger mode at once); item 2 of "What must be true in software" in [24](24-sku-framework.md) §9.10.10; the "Charging, fuel gauge, USB-C" and "RTC" rows of the table in [24](24-sku-framework.md) §9.3; take `rtc.offset` and `usb.*` (those confirmed) out of the board file's `unverified`.
- Do not: charge a hand-made carrier and its battery unattended (the battery's protection is unverified).

### 9.3 Plugging the charger into a phone that is off

- Run: power off, plug the charger in, the UART recording.
- Expect: the charger's screen comes up (`phone-charger.target`), not the whole system: since abl-kario's 0010 every power-on by a charger adds `androidboot.mode=charger` to the command line, whatever `devinfo`'s `is_charger_screen_enabled` says ([28](28-battery.md) §10, **not tried on a phone**); the kernel command line on the UART has `androidboot.mode=charger`, and `fastboot getvar off-mode-charge` says 1.
- Evidence: `uart-charger-off.log`, `charger-off.txt`.
- Record in: the "What starts it" paragraph of "The QCM6490 phones" in [28](28-battery.md) §10 (**not tried on a phone**).
- Do not: `fastboot oem off-mode-charge`, `oem enable-charger-screen` (refused by the rules, and not taken up in [28](28-battery.md) §10).

## 10. Suspend and wake-up

### 10.1 How deep the SoC sleeps when suspended

- Run: `systemctl stop phone-bringup-awake` (the bring-up image does not suspend with USB connected); `mount -t debugfs none /sys/kernel/debug`; before and after a suspend `cat /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd` and `cat /sys/power/suspend_stats/success /sys/power/suspend_stats/fail`; `cat /sys/power/mem_sleep`; screen off, wait 30 seconds (`sleep: mem until …` in the Shell's log).
- Run, for what holds the SoC up (added 2026-12-18, [28](28-battery.md) §13.2 "The QCM6490's power path"; **not tried on a phone**): `grep -H . /sys/kernel/debug/qcom_stats/*` (sc7280 also has `ddr` and the subsystem `wpss`); `grep . /sys/bus/platform/devices/*/state_synced | grep ':0$'` and `dmesg | grep -E 'sync_state\(\) pending|Forcing sync_state'`; `grep . /sys/kernel/debug/clk/LPASS_*/clk_prepare_count`; `grep -w -c ALC /sys/kernel/debug/cmd-db`; then an hour suspended and `phone-dev standby-report -hours 1` (its `SoC`, `sync_state` and `LPASS votes held` lines, its crystal leak line).
- Expect: `mem_sleep` with `[s2idle]` chosen; the `aosd` and `cxsd` counts rise at every suspend (on the 6T they never did, [28](28-battery.md) §13.2), `suspend_stats`' failures do not.
- Expect, from the source (**inferred**): on today's kernel (no `fw_devlink.sync_state=timeout` on the command line, no venus or IPA firmware in a developer image) `state_synced` is 0 for the interconnects, `18200000.rsc:power-controller`, gcc, gpucc and videocc, `dmesg` says `sync_state() pending due to` venus, IPA and the GMU, and `aosd` and `cxsd` stay at 0; `LPASS_HW_MACRO` and `LPASS_HW_DCODEC` are prepared at every suspend (4 each on the reference phones: the LPI pin controller and three codec macros; 1 each on the flip); `ALC` is in cmd-db (whether the bootloader leaves a vote on it Linux cannot read: `aosd` still 0 once the rest is fixed says it does). With kario-bsp's fixes (wtb tasks of wt-qcm6490pm): no `state_synced` 0 but gcc and gpucc (the GMU), no `LPASS votes held` line, `aosd` and `cxsd` over 90 % of the time suspended, `adsp`, `cdsp` and `wpss` asleep nearly 100 %, the modem mostly asleep (its paging wakes it every 1.28 s).
- Evidence: `suspend.txt` (the counts before and after), `holders.txt` (the `state_synced` 0s, the `dmesg` lines, the `LPASS_*` counts, the `ALC` count) and the standby report's zip.
- Record in: item 1 of "What must be true in software" in [24](24-sku-framework.md) §9.10.10 (**estimate**, **not verified**); the "How deep the kernel sleeps" row of the table in [28](28-battery.md) §13.2 (how deep the reference phones' QCM6490 sleeps on mainline **not verified**); each item of [28](28-battery.md) §13.2 "The QCM6490's power path" (seen or not).
- Do not: take a suspend with USB connected for the result (USB's current, `phone-bringup-awake`).

### 10.2 Wake sources

- Run: suspended, wake it with one at a time: the power key, a keypad key (GPIO 77), opening the flip's lid (GPIO 90), an RTC alarm (the clock app, 2 minutes ahead), an incoming call and SMS, plugging in a charger; each time `cat /sys/power/pm_wakeup_irq`, `journalctl -b -u phone-display | grep -i wake`. Move the phone and cover the light and proximity sensor, and see whether it wakes.
- Run, added 2026-12-18 ([28](28-battery.md) §13.2 "The QCM6490's power path"; **not tried on a phone**): before the call, `ls /sys/bus/rpmsg/devices/4080000.remoteproc:glink-edge.IPCRTR.-1.-1/power/` and `cat` its `wakeup` if there; before plugging in a charger, `cat /sys/bus/auxiliary/devices/pmic_glink.power-supply.0/power/wakeup` (kario-bsp's 0013); with Wi-Fi connected, switch the access point off while suspended (Kario's WoWLAN trigger `disconnect`, [28](28-battery.md) §3); a paired Bluetooth device (a headset) connecting while suspended. Each time `grep "^ *$(cat /sys/power/pm_wakeup_irq):" /proc/interrupts` names the interrupt.
- Expect: all of the above wake it ([24](24-sku-framework.md) §9.10.10 item 2: the modem through GLINK's IPCRTR channel, enabled by `phone-qcom-wake`'s udev rule); the accelerometer, the light and proximity sensor and Wi-Fi broadcasts do not.
- Expect, from the source (**inferred**): on a kernel without kario-bsp's patch 0012 the modem's channel has no `power/wakeup` (6.18's GLINK makes no channel able to wake the system), so the call and the SMS arrive only at the next wake; with 0012 (2026-12-18, wtb-qcm6490glinkwake) `wakeup` reads `enabled`, while suspended the call rings and the SMS arrives within seconds, and the Shell's `sleep: woke after …` line names `4080000.remoteproc:glink-edge.IPCRTR.-1.-1` among its wake-up sources. The charger beside the modem: on a kernel without kario-bsp's patch 0013 `pmic_glink.power-supply.0` has no `power/wakeup`, and a plug or unplug wakes nothing; with 0013 (2026-12-18, wtb-qcm6490chargerwake) `wakeup` reads `enabled`, plugging in and pulling out both wake it, and the wake-up source is `pmic_glink.power-supply.0`. Try the call and the charger again after a suspend long enough for `aosd` in `qcom_stats` to rise: the modem's and the ADSP's GLINK interrupts are both the IPCC's (GIC SPI 229), which the PDC does not route, and only that shows whether they wake a module in AOSS sleep. If plugging in does not wake it: find the wake-up source `qcom-battmgr-usb` with `grep -H . /sys/class/wakeup/wakeup*/name` and see whether its `event_count` rose: if it did, the notification came and woke nothing, so check that the kernel carries 0013 (whether the `power/wakeup` above is there); if not, the firmware sent nothing or the interrupt did not reach. Wi-Fi wakes it through `ce2` (ath11k's copy engine 2), Bluetooth through `99c000.serial:wakeup` (its UART's wake interrupt, GPIO 31, a PDC pin); the standby report counts them as Wi-Fi and Bluetooth.
- Evidence: `wake.txt` (each source woke it or not, `pm_wakeup_irq` and its name, the IPCRTR channel's `power/` listing, `pmic_glink.power-supply.0`'s `power/wakeup`, and when the charger woke nothing `qcom-battmgr-usb`'s `event_count` before and after).
- Record in: item 2 of "What must be true in software" in [24](24-sku-framework.md) §9.10.10; the "Wiring" row of the table in [24](24-sku-framework.md) §9.4 (the keypad's GPIO 77 waking the SoC, **not verified**); the end of "The QCM6490 phones" in [28](28-battery.md) §10 (whether the charger wakes it); "The modem's wake" and "The charger's wake" in [28](28-battery.md) §13.2 "The QCM6490's power path" (whether they wake it out of AOSS sleep).
- Do not: leave the phone overnight when only one wake source works (if it does not wake, only pulling the battery helps).

### 10.3 A night's standby and the current at the battery

- Run: charge it full, unplug USB, screen off, a night with a SIM card in; in the morning `phone-dev standby-report` ([28](28-battery.md) §5.2). Another time: USB disconnected, a power analyser at the battery measuring the suspended current; the flip measured with the lid shut, and the outer display's EXTCOMIN on an oscilloscope to see whether it keeps its 64 Hz while suspended ([24](24-sku-framework.md) §9.10.13 item 6).
- Run, the A/B hours (added 2026-12-18, [28](28-battery.md) §13.2 "The QCM6490's power path"; **not tried on a phone**), each on its own boot, with the analyser on and an hour suspended after the step, then `phone-dev standby-report -hours 2` and `reboot`: (1) the waiting `sync_state`s forced, as the kernel's `fw_devlink.sync_state=timeout` would: `for f in /sys/bus/platform/devices/*/state_synced; do [ "$(cat "$f")" = 0 ] && printf 1 > "$f"; done` (the kernel takes exactly `1`, without a newline: `echo 1` is refused), then `dmesg | tail` and the same `grep` as §10.1 (all 1 now); if the phone freezes, hold the power key and write down which write froze it (the timeout would freeze it too). (2) The sound drivers unbound: `ls /sys/bus/platform/drivers/snd-sm8250/` shows the card's device (the reference phones; on the flip skip to the pin controller), `echo <it> > /sys/bus/platform/drivers/snd-sm8250/unbind`; then the same for `va_macro`, `rx_macro` and `tx_macro`, and last `qcom-sc7280-lpass-lpi-pinctrl`; `grep . /sys/kernel/debug/clk/LPASS_*/clk_prepare_count` shows 0s.
- Run, the charger's notifications (added 2026-12-18, kario-bsp's 0013, "The charger's wake" in [28](28-battery.md) §13.2 "The QCM6490's power path"; **not tried on a phone**): over the unplugged night, at bedtime and in the morning, find the wake-up sources `qcom-battmgr-bat` and `pmic_glink.power-supply.0` with `grep -H . /sys/class/wakeup/wakeup*/name` and write down the `event_count` in their directories; over another night on the charger, write down `pmic_glink.power-supply.0`'s `event_count` in the morning as well, and count how many times it woke the phone with `journalctl -b | grep 'sleep: woke after' | grep -c pmic_glink.power-supply.0`.
- Expect: the standby report's "Budget" section against the SKU's `[battery]` (the T9 and the QWERTY 2500 mAh with seven days of light use, the flip 1800 mAh with three days of light use and seven of standby); the suspended current within 0.5 mA of SG560D-CE's figure in Quectel's manual (table 60, a 1.28 s paging cycle: camped on LTE-FDD 5.49 mA, LTE-TDD 5.56 mA, whichever the phone camps on) ([24](24-sku-framework.md) §9.10.10 item 1). Passing this is not a week: with 0.5 mA more, the 2500 mAh bar phone gets about 6.9 days of light use ([28](28-battery.md) §13.1's formula, deep standby).
- Expect, the numbers in full (**estimates**, [28](28-battery.md) §13.1 and §13.4): a week of light use on 2500 mAh needs at most 5.85 mA suspended, 0.36 mA above the module's 5.49 mA; with 0.5, 1, 2 or 5 mA more, light use comes to 6.9, 6.7, 6.2 or 5.2 days. With today's kernel (**inferred**) the SoC reaches neither AOSS sleep nor CX collapse and the current is the 6T's kind of floor (33 to 38 mA there), far above it; A/B (1) and (2) say how much of that each blocker is: `aosd` and `cxsd` rising and the current falling after (1) blames `sync_state`, after (2) LPASS's votes, after neither the bootloader's `ALC` vote or something not yet seen (the crystal line, `runtime-active`).
- Expect, the charger's notifications (**inferred**): `qcom-battmgr-bat`'s `event_count` rise divided by the hours is the firmware's battery reports per hour, and none of them wakes the phone; over the unplugged night `pmic_glink.power-supply.0`'s `event_count` stays 0: each count is a notification that came with no charger in, and a wake (about 0.003 mA per daily wake, 0.29 mA for 96 a day, "What misses the target" in [24](24-sku-framework.md) §9.10.10). Over the night on the charger, write down how many times it woke the phone (that energy comes from the charger, not the battery).
- Evidence: `standby-report.txt`, `standby-current.txt` (the conditions and the numbers: the radio access technology, band and the network's paging cycle recorded with the current); `ab-syncstate.txt` and `ab-sound.txt` (each A/B hour's standby report zip, its `qcom_stats` before and after, and the current); `charger-notifications.txt` (each wake-up source's `event_count` at bedtime and in the morning on both nights, and the wakes on the charging night).
- Record in: the status of [28](28-battery.md) §5.2 (**not tried on a phone**), the table of [28](28-battery.md) §13.4 (a column for the QCM6490); the table of [24](24-sku-framework.md) §9.10.10 (changed to the numbers measured, **estimate** replaced by measured); [28](28-battery.md) §13.2 "The QCM6490's power path" (what each A/B hour moved); the charger's notifications in "The charger's wake" in [28](28-battery.md) §13.2 "The QCM6490's power path" and "Waking" in §10 "The QCM6490 phones", and item 2 of "What must be true in software" in [24](24-sku-framework.md) §9.10.10 (notifications with no charger in go into "What misses the target" at the measured rate); the numbers go to the owner for the verification baseline (§1.3).
- Do not: measure with USB or the UART's power pin connected; take one night's numbers as the seven-day verdict (state the conditions); stop the ADSP for an hour as on the 6T ([45](45-6t-checklist.md) §14.19): on the QCM6490 it also runs the battery's gauge and charger and USB-C (`pmic_glink`).

## 11. NFC and the eSE (SN220)

This section's drivers and device tree are in kario-bsp as merged on 2026-12-14 (the recipe `nxpnfc` and kernel patch 0006, [24](24-sku-framework.md) §9.14.6), and it follows kario-bsp's README "NFC bring-up checklist". Only on a candybar with the SN220 fitted (the T9 and the QWERTY, board file `qcm6490-ref`); the flip's tree has no NFC nodes ([24](24-sku-framework.md) §9.14.4), so skip this section there. i2c-tools is not in the image: for `i2cdetect`, use an image of your own with `IMAGE_INSTALL:append = " i2c-tools"`.

### 11.1 The drivers, both nodes, the device tree and the clock

- Run: `lsmod | grep -e nfc_i2c -e p73`; `modinfo -F signer nfc_i2c` and `modinfo -F signer p73`; `dmesg | grep -i -e nfc -e p61 -e p73`; `readlink /sys/bus/i2c/devices/9-0028/driver`; `i2cdetect -y 9` (needs i2c-tools, above); `ls -l /dev/nxp-nci /dev/p73`; `mount -t debugfs none /sys/kernel/debug` (not if §10.1 mounted it), `grep -e 'gpio89 ' -e 'gpio91 ' -e 'gpio92 ' /sys/kernel/debug/gpio`. Against the schematic, see the SN220's clock: a crystal, or the module's clock requested on CLKREQ (GPIO 91); and how fast the eSE's SPI may run.
- Expect: both modules loaded (`p73` depends on `nfc_i2c`), signed by `Kario kernel modules (development)`; no probe error in dmesg (the SPI core may say `SPI driver p73 has no spi_device_id for nxp,p61`: harmless, it binds by `spi:p61`); `9-0028`'s driver NXP's, not mainline's `nxp-nci_i2c` (the machine's kernel does not build it); `i2cdetect` showing `UU` at 28 (the driver holds it); `/dev/nxp-nci` and `/dev/p73` both `crw-rw----`, root's in group phone-nfcd (kario's udev rule; the `p73` line came on 2026-12-15, and on older images it is `crw-------`, root's). GPIO 89 (the interrupt) an input with a pull-down, 92 (VEN) an output, high (the driver powers the controller at probe, nfcd needs no ioctl), 91 an input with a pull-down (as patch 0006 has it for now): with a crystal 91 stays idle so; with the module's clock CLKREQ needs a pin state and a clock of its own (a kario-bsp change). The eSE's SPI runs at 8 MHz (NXP's driver allows up to 25 MHz), a placeholder too: record it if the schematic or NXP's papers say otherwise.
- Evidence: `nfc-driver.txt` (only dmesg's NFC lines).
- Record in: the "NFC and secure element" row of the table in [24](24-sku-framework.md) §9.3 (**not tried on a phone**); the kario-bsp bullet of [24](24-sku-framework.md) §9.14.6 (**not tried on a phone**; the clock, CLKREQ and the SPI rate in "Still open" changed as the schematic has them); the "I2C", "Interrupt", "Enable", "Clock" and "eSE's SPI" rows of the table in [24](24-sku-framework.md) §9.14.3 (**not verified**).
- Do not: change the device tree's pin numbers or levels to see whether it probes (check the schematic first, §1.1); `rmmod nfc_i2c` while nfcd holds the node open (NXP's driver is not removed cleanly then).

### 11.2 Resetting the controller through `/dev/nxp-nci` with nfcd stopped

- Run: `systemctl stop phone-nfcd`; send NCI's CORE_RESET as below and read the response and the notification (`<n>` is the notification header's third byte, which `hexdump` prints in hex: give it in decimal); then `systemctl start phone-nfcd`.

```sh
exec 3<>/dev/nxp-nci
printf '\040\000\001\001' >&3                      # CORE_RESET_CMD, reset the configuration
dd bs=4 count=1 <&3 2>/dev/null | hexdump -v -e '/1 "%02x "'; echo      # 40 00 01 00: CORE_RESET_RSP, OK
dd bs=3 count=1 <&3 2>/dev/null | hexdump -v -e '/1 "%02x "'; echo      # 60 00 <n>: CORE_RESET_NTF's header
dd bs=<n> count=1 <&3 2>/dev/null | hexdump -v -e '/1 "%02x "'; echo    # the reason, configuration, NCI version, manufacturer, firmware version
exec 3>&-
```

- Expect: the response `40 00 01 00`; the notification header `60 00 <n>`, its payload's third byte the NCI version `20` (2.0), its fourth the manufacturer `04` (NXP, by which nfcd names the elements, [30](30-nfc.md) §6.4), its last few the firmware's version (record it: the owner's firmware decision needs it, [24](24-sku-framework.md) §9.14.6). `dd` never returns: no interrupt came; see GPIO 89 and 92 in §11.1.
- Evidence: `nfc-core-reset.txt` (the bytes of the three reads).
- Record in: the kario-bsp bullet of [24](24-sku-framework.md) §9.14.6 (**not tried on a phone**) and the firmware bullet (the factory firmware's version); [30](30-nfc.md) §8.2 (the NCI backend tested against a fake controller only).
- Do not: send it while nfcd runs (the two would take each other's packets); send the `NFC_SET_PWR` ioctl or put the controller into download mode (the board has no download pin wired, and whether to download firmware waits for the owner, [24](24-sku-framework.md) §9.14.6; a controller stuck in download mode needs NXP's firmware library to recover).

### 11.3 nfcd, the elements behind the controller, reading and waking

- Run: with NFC on (Settings › More connections › NFC), `systemctl start phone-nfcd`; `cat /sys/dev/char/$(cat /sys/class/nxpnfc/nxp-nci/dev)/device/power/wakeup`; `journalctl -u phone-nfcd`; the controller's name on the last line of Settings › More connections › NFC ([30](30-nfc.md) §5). Look again with a SIM that has SWP (an operator's NFC SIM, a super SIM), with both in if there is a second socket; and once more with a plain SIM. In Cards, "Add door card", hold a door card to the coil on the back. Suspended (as in §10.1), bring a reader near (another phone in reader mode, or a door's reader); once awake, `cat /sys/power/pm_wakeup_irq` and see in `/proc/interrupts` which interrupt it is. NFC off: first switch it off in Settings › More connections › NFC, look at `power/wakeup` again and suspend a few times; then `systemctl stop phone-nfcd`, look again and suspend a few times; compare `cat /sys/power/suspend_stats/fail` before and after each.
- Expect: with NFC on, `power/wakeup` says `enabled` (written by nfcd's `WakeSource`; kario-bsp's patch 0001 makes `device` the I2C device `9-0028`). nfcd's log shows the controller initialised; the NFCEEs `0xC0` (the eSE, `eSE1`), `0x80` with an SWP SIM in (`SIM1`), and `0x81` with a second (`SIM2`); the controller's name like "secure elements eSE1 (NFCEE C0), SIM1 (NFCEE 80)". Record whether `0x80` is missing or fails to enable with a plain SIM. The door card read (NCI gives only the UID, [30](30-nfc.md) §8.1). The suspended phone woken by the reader's field, `pm_wakeup_irq` the controller's interrupt (GPIO 89). With NFC off (both ways) `power/wakeup` says `disabled` (written by nfcd, [30](30-nfc.md) §8.2), the phone suspends and stays suspended, `fail` not growing, and a reader's field does not wake it: i2c-core arms the controller's wake-up interrupt for `wakeup-source` from probe on, so without that `disabled` a controller holding it high would abort every suspend; if it does, record which way NFC was off.
- Evidence: `nfc-nfcd.txt` (`power/wakeup`, nfcd's log lines about the controller and NFCEEs, the controller's name with each kind of SIM), `nfc-wake.txt` (whether the card was read, `pm_wakeup_irq`, `suspend_stats` before and after suspending with NFC off).
- Record in: the "Each element has a name" bullet of [30](30-nfc.md) §6.4 (which IDs the SN220 lists **not verified**); "What the hardware must do" in [30](30-nfc.md) §8.3 (the field interrupt as a wake-up source, **not tried on a phone**); question 4 for NXP in [24](24-sku-framework.md) §9.14.5 (the NFCEE IDs); the "NFC and secure element" row of the table in [24](24-sku-framework.md) §9.3; delete `nfc` from the board file's `unverified` (once a card is read and the NFCEEs are right).
- Do not: try a payment at a real gate or till (no issuer has put a card in the eSE or the SIM, [30](30-nfc.md) §10); put a card's UID or a SIM's ICCID in the evidence (§1.3).

### 11.4 The eSE over SPI: its ATR, the ISD and `se.readers`

nfcd opening channels over the eSE's own SPI was written on 2026-12-15 and tested against a fake eSE only ([30](30-nfc.md) §6.4 "Apps reaching a real eSE over SPI", **not tried on a phone**); this step is its first touch of a real chip. It needs an image from 2026-12-15 on (the board file with `nfc_ese`, the udev rule with `p73`, §11.1).

- Run: `systemctl stop phone-nfcd`; `phone-nfcd --probe-ese` (it opens `/dev/p73` as `sku.json`'s `nfc_ese` says, reads the ATR and SELECTs the ISD on a logical channel); `systemctl start phone-nfcd`; `journalctl -u phone-nfcd -b | grep eSE1`. Install Transit SE Sample (`examples/setransit`) in developer mode and open it: it takes the first element `se.readers` gives, opens a session and a channel to its purse applet.
- Expect: `--probe-ese` prints two lines within a few seconds: `ATR` and the ATR in hex (NXP's layout: the first 5 bytes the vendor ID, the 9th and 10th the BWT in milliseconds, the 14th the default IFSC), and `ISD` and the ISD's answer to the SELECT, starting `6F` and ending `9000`. nfcd's log has no error starting `eSE1:`. The sample app does not say "no such secure element" (that would be nfcd not reaching the eSE) but gives the eSE's own answer: a factory eSE has no such purse applet and most likely no rule for it in its ARA-M, so "Refused: the secure element's access rules do not let this app reach the applet" or "…no such applet in the secure element". That shows `se.readers` listing `eSE1` present, and the rules and the channel reaching the eSE over SPI.
- Evidence: `nfc-ese.txt` (the two lines `--probe-ese` printed, the log's `eSE1` lines, the sample app's sentence).
- Record in: "Apps reaching a real eSE over SPI" in [30](30-nfc.md) §6.4 (the real ATR's layout and BWT; delete what matched from "Not verified"); the phone-nfcd bullet of [24](24-sku-framework.md) §9.14.6; delete `nfc_ese` from the board file's `unverified` (once the ATR reads and the ISD answers).
- If not: it says the device is busy: phone-nfcd is not stopped, or another process holds `/dev/p73`. It says the eSE did not answer in time: see `/dev/p73`, dmesg's `p61` lines and the SPI rate in §11.1, and run it again after 3 s (whenever the eSE does not answer the interface reset, it cold-resets the eSE through the controller and tries once more, and NXP's driver cold-resets at most once in 3 s). It says the link broke down, or the ATR does not look as above: record the whole sentence and the ATR and hand them to kario (NXP's framing or BWT does not match the real chip, [30](30-nfc.md) §6.4). It says `the ISD's SELECT: no such applet` (the ISD answered `6A82` or `6999`): this eSE does not let the ISD be selected on a logical channel, the link itself is fine; record it and go on to the sample app.
- Do not: run `--probe-ese` while phone-nfcd runs (the device has one opener at a time, and nfcd's eSE channels would break); send the ISD anything but a SELECT (INSTALL, PUT KEY and DELETE need the issuer's keys, and too many failures make the ISD lock the card, [30](30-nfc.md) §6.3).

## 12. The factory package and factory mode

### 12.1 The factory package against Quectel's partition table

- Run: on the computer `python3 tools/sku.py check --partition-xml qcm6490-ref <partition.xml>`; Quectel's `ptool.py` on the same `partition.xml` for `rawprogram<N>.xml`, `patch<N>.xml`, `gpt_main<N>.bin`, `gpt_backup<N>.bin`; `python3 tools/factorypkg.py --board qcm6490-ref --partition-xml <partition.xml> --rawprogram <rawprogram0.xml> … --deploy <WORK>/build/tmp/deploy/images/kario-qcm6490 --vendor-rows <the package directory>` (the arguments as the head of `tools/factorypkg.py` explains them).
- Expect: the package made, nothing refused (a partition on the never-write list, an image bigger than its partition, a missing row would be); each `kario-rawprogram<LUN>.xml`'s sectors those of ptool's row; with `--vendor-rows` the file names of Kario's rows in the vendor's `rawprogram` empty; still missing ptool's `gpt_main<N>.bin`, `gpt_backup<N>.bin`, `patch<N>.xml` from the same run (**not implemented**), taken from ptool's output.
- Evidence: `factorypkg.txt` (the command, the output, the package's `SHA256SUMS`).
- Record in: the factory package bullet of "How the line writes it" in [43](43-phone-partitions.md) §8.5 (no package made from a real build yet; whether the line's tools take these rows, **unverified**).
- Do not: put never-write partitions into the package; change the sectors ptool gave.

### 12.2 Flashing the factory package through EDL

- Run: the board in EDL; with Quectel's firehose programmer and qdl (or Quectel's tool) run only the package's `rawprogram` and `patch` files, not the vendor's own: `qdl --storage=ufs <prog_firehose_*.elf> <rawprogram*.xml> <patch*.xml>` (SG560D is UFS, [24](24-sku-framework.md) §9.2.2; §4.1). Boot once flashed.
- Expect: each of Kario's partitions written once; `persist`, the EFS, `devinfo` and `frp` untouched (compare hashes with §2.3's backup after flashing); the boot goes into factory mode (§12.3).
- Evidence: `edl-flash.log`, `edl-after.txt` (the hashes of the partitions that must not change, after flashing, against the backup).
- Record in: the "The partition table and images" row of the table in [43](43-phone-partitions.md) §8.6 (whether the line's tools take it **unverified**); the "The factory package" row of the table in [43](43-phone-partitions.md) §8.8.4 (what only a board tells: that the line's tools take it).
- Do not: run the vendor's own `rawprogram` and the package's together (Kario's partitions written twice, and files of the same name may take each other's place); try the VIP signed digest table on an unfused sample (it belongs to fused boards, [43](43-phone-partitions.md) §8.5).

### 12.3 Factory mode and the shipped flag

- Run: a boot just after flashing, with no shipped flag (§12.2, or §3.2's first boot): `cat /proc/cmdline`; `ls -l /var/lib/phone/factory/`; `phone-factory-test --auto --out /tmp/factory-auto.json; echo exit=$?` (the way of [45](45-6t-checklist.md) §14.24); go through the factory screen's items (the SKU's plan has `audio.ucm` and `microphone`, [24](24-sku-framework.md) §9.13.3); `fastboot getvar slot-successful:<slot>`. Last, `fastboot oem kario-ship` and boot.
- Expect: the command line has `kario.factory=1`; the Shell shows only the factory test ([31](31-lock-and-biometrics.md) §13.4); `phone-factory-test` runs this SKU's plan through ([40](40-testing.md) §10); once the factory screen is up the slot is marked good ([43](43-phone-partitions.md) §8.2); after `oem kario-ship` no more factory mode.
- Evidence: `factory-mode.txt`, `factory-auto.json` (kept in the results directory only).
- Record in: [40](40-testing.md) §10.6 (the OnePlus 6T's line says **not tried on a phone**; add a line for the QCM6490 reference phones); the "Factory and rescue boots" row of the table in [43](43-phone-partitions.md) §8.2, the "The shipped flag" row of the table in [43](43-phone-partitions.md) §8.6.
- Do not: connect this board to a real station or let it take a real device certificate: a board with the test key is green when locked, and the product's CA would issue it one (the "The device certificate" row of the table in [43](43-phone-partitions.md) §8.6).

## 13. Video in web pages: Venus and the MP4 pages

The owner's decision of 2026-12-19: bilibili's mobile pages play on the QCM6490 products too, their H.264 and HEVC decoded by the SoC ([14](14-tui-route-and-app-framework.md) §5's "Video in web pages"; development machine's container and QEMU ✓; **not tried on a board**). The three SKUs do not say `web = true` yet ([24](24-sku-framework.md) §9.12), so their images have no web view: this section builds one with it. What the board needs, from the source (**inferred** until this section has run): the 6.18.54 kernel builds `CONFIG_VIDEO_QCOM_VENUS=m` (arm64's defconfig has it, `phone-qcom.cfg` holds it, and `tools/sku.py` checks the boards' video codec part against it) and the machine installs every module (`kernel-modules`); in 6.18.54 only venus knows `qcom,sc7280-venus` (iris also knows it by 7.1, and then both drivers would claim the node; udev gives either's decoder node to the web view). Venus loads the node's `firmware-name`, which the overlay sets to `qcom/qcm6490/kario-ref/venus.mbn` (without it `qcom/vpu-2.0/venus.mbn`), and starts it through TrustZone (PAS), which takes it only signed for the module: Quectel delivers it (§1.1; [24](24-sku-framework.md) §9.2.4 item 12).

### 13.1 Venus up: its driver, its firmware, the decoder's node

- Run: the image with the web view, §1.1's line with `:yocto/kas/webview.yml` after `KASEXTRA`'s file (`make sku … SKU=ref-t9-qcm6490-4g … KASEXTRA=yocto/kas/local-bsp.yml:yocto/kas/webview.yml`; the flip's SKU for the flip), Venus's firmware installed as §1.1 says, flashed as §3.2. The build's firmware check (`phone-fwcheck`, its list as in [24](24-sku-framework.md) §9.12) goes into the evidence. On the board:

  ```
  lsmod | grep -E '^(venus|iris)'
  dmesg | grep -i -E 'venus|iris|aa00000|video-codec' | tail -30
  for v in /sys/class/video4linux/video*; do echo "${v##*/} $(cat $v/name)"; done
  ls -l /dev/video*; grep phone-videodec /etc/group
  tr -c '[:print:]' '\n' < /lib/firmware/qcom/qcm6490/kario-ref/venus.mbn | grep -m 3 -E 'VERSION|VIDEO\.'
  ```

- Expect (**inferred** from 6.18.54's source): the build's check has no `MISSING` line for `video-codec@aa00000 (venus)`; `venus_core`, `venus_dec` and `venus_enc` loaded, no iris; no firmware, PAS or `hfi` error of `aa00000.video-codec` in `dmesg`; two video4linux devices, `qcom-venus-decoder` and `qcom-venus-encoder`; the decoder's node `crw-rw----` of `root phone-videodec`, the encoder's not in that group; `phone-videodec:x:9820:`; the firmware's version string (write it down).
- Evidence: `venus.txt` (the firmware check's lines too).
- Record in: the "Video codec" row of the table in [24](24-sku-framework.md) §9.3 (its **not tried on a board**, and "**inferred**" for which driver and which file); [24](24-sku-framework.md) §9.2.4 item 12 (the file's name in Quectel's delivery, its version, whether 6.18's venus starts it).
- Do not: put Quectel's `venus.mbn` in the repository or the results directory (it is signed for the module and not Kario's to publish); go on to §13.2 without the two video4linux devices.

### 13.2 bilibili's mobile page, DASH over MSE and HLS play, with their sound

- Run: [45](45-6t-checklist.md) §14.131's steps 2 to 5 on this board (the same pages, `http://127.0.0.1:8791/web-test/mp4/`; `systemctl is-active phone-chatsrv` says `active` in this image), the address typed on the QWERTY's keys or the T9's; the sound needs the ADSP's firmware and §7.1's card. Then, if the board has a network (§6.2's mobile data, or Wi-Fi), a video on bilibili's mobile site (`https://m.bilibili.com/`), 30 seconds, without logging in.
- Expect: the titles `MP4 played: H.264+AAC`, `MSE played: HEVC+AAC` and `HLS played: H.264+AAC`, the picture moving, the tones heard with the sound card up; the Shell's line `web process for com.phone.browser: pid N (memory M MB, …video decoder /dev/videoN)` names 13.1's decoder node; bilibili's video plays with picture and sound (**inferred**, as on the 6T).
- Evidence: `webvideo.txt` ([45](45-6t-checklist.md) §14.131's step 4 lines and each page's last title), photos of the screen.
- Record in: the "Video in web pages" item of [24](24-sku-framework.md) §9.12 and [14](14-tui-route-and-app-framework.md) §5's "Video in web pages" (**not tried on a phone** for the QCM6490), the Chinese and the English together; the image's size and `super`'s margin with the web view ([43](43-phone-partitions.md); the first image of this board with it).
- Do not: put `web = true` in the SKUs from this result alone (the owner's decision, with the size margin; a ready task); log in to the sites.

## 14. Not in this checklist yet, and what a first board cannot answer

- Items not written yet (one step each, written as above): Wi-Fi and Bluetooth (WCN6750), the two cameras and focus, the light and proximity sensor, the accelerometer and vibration (all in the table of [24](24-sku-framework.md) §9.3, **not verified**), the 3.5 mm headset (Kario **not implemented**, [24](24-sku-framework.md) §9.13.4 item 5), the GPU (`paint_gpu` is `off`, [24](24-sku-framework.md) §9.12), the whole system update path ([45](45-6t-checklist.md) §14.13; this checklist's §3.4 installs one bundle only), the last reboot's reason and pstore ([45](45-6t-checklist.md) §14.52).
- What a first board cannot answer: the whole fused chain (Sectools, the OEM key in the HSM, the VIP digest table, the "Fuses, the whole chain signed with the OEM key" and "Signing" rows of the table in [43](43-phone-partitions.md) §8.8.4); the flip's outer display picture and the OK key's fingerprint (Kario **not implemented**, [24](24-sku-framework.md) §9.10.9, §9.10.5); the call's sound (waiting for q6voice in the kernel, §7.3); off-mode charging (§9.3, abl-kario's 0010 not built); the watchdog (waiting for Gunyah's driver, §4.4); apps reaching the eSE through OMAPI (nfcd's channel over `/dev/p73`, Kario **not implemented**, [30](30-nfc.md) §6.4).
