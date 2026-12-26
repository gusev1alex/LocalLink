package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// WinVerifyTrust, generic Authenticode policy. No registration of catalogs,
// imported trust roots, execution of package code or certificate-store writes.
var vddTrustDLL = syscall.NewLazyDLL("C:\\Windows\\System32\\wintrust.dll")

type vddTrustData struct {
	size                   uint32
	policy, sip            uintptr
	ui, revocation, choice uint32
	subject                unsafe.Pointer
	action                 uint32
	state, url             uintptr
	flags, context         uint32
	signatureSettings      uintptr
}
type vddTrustFile struct {
	size                 uint32
	path                 *uint16
	handle, knownSubject uintptr
}
type vddTrustMember struct {
	size, version        uint32
	catalog, tag, member *uint16
	handle               uintptr
	digest               *byte
	digestLen            uint32
	ctl, admin           uintptr
}

// SP_INF_SIGNER_INFO_V2_W is the current SetupAPI layout. V1 omits SignerScore.
type vddINFSignerInfo struct {
	size                     uint32
	catalog, signer, version [260]uint16
	signerScore              uint32
}

func verifyVDDTrust(choice uint32, subject unsafe.Pointer, cacheOnly bool) error {
	proc := vddTrustDLL.NewProc("WinVerifyTrust")
	if err := proc.Find(); err != nil {
		return err
	}
	action := syscall.GUID{Data1: 0x00aac56b, Data2: 0xcd44, Data3: 0x11d0, Data4: [8]byte{0x8c, 0xc2, 0, 0xc0, 0x4f, 0xc2, 0x95, 0xee}}
	data := vddTrustData{
		ui: 2, revocation: 1, choice: choice, subject: subject, action: 1,
		flags: 0x80 | 0x2000, // Check the chain excluding the root. Reject MD2/MD4.
	}
	if cacheOnly {
		data.flags |= 0x1000 // WTD_CACHE_ONLY_URL_RETRIEVAL
	}
	data.size = uint32(unsafe.Sizeof(data))
	call := func() uint32 {
		status, _, _ := proc.Call(^uintptr(0), uintptr(unsafe.Pointer(&action)), uintptr(unsafe.Pointer(&data)))
		return uint32(status)
	}
	status := call()
	data.action = 2 // WTD_STATEACTION_CLOSE even after rejection
	closeStatus := call()
	if status != 0 {
		if cacheOnly && (status == 0x80092013 || status == 0x800b010e) {
			// A stale revocation cache does not mean the driver was tampered
			// with. Never fall back to skipping revocation or contacting a URL.
			return fmt.Errorf("Windows не смогла проверить отзыв сертификата по локальному кэшу (0x%08X). При доступе к сети повтори проверку исходного ZIP через VerifyDisplay.ps1 без -Stage.", status)
		}
		return fmt.Errorf("Windows отклонила подпись или цепочку доверия WinVerifyTrust (0x%08X)", status)
	}
	if closeStatus != 0 {
		return fmt.Errorf("WinVerifyTrust не завершила проверку (0x%08X)", closeStatus)
	}
	return nil
}

// Lock the actual files for the entire check. Preserve raw file pins even
// though the PE digest used by the catalog excludes parts of the image.
func openVDDFile(path, pin string) (*os.File, error) {
	if filepath.Clean(path) != path {
		return nil, errors.New("некорректный путь к файлу VDD")
	}
	if _, err := localC(path); err != nil {
		return nil, err
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	var fi syscall.ByHandleFileInformation
	if err = syscall.GetFileInformationByHandle(h, &fi); err != nil || fi.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		f.Close()
		return nil, errors.New("нужен обычный файл драйвера на C:")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err == nil {
		err = checkVDDBytes(raw, pin)
	}
	if err == nil && pin == pinnedVDDCatalog {
		err = checkVDDPublisher(raw)
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return f, nil
}

func verifyVDDCatalog(cat, inf, dll *os.File, cacheOnly bool) error {
	catName, err := syscall.UTF16PtrFromString(cat.Name())
	if err != nil {
		return err
	}
	file := vddTrustFile{path: catName, handle: cat.Fd()}
	file.size = uint32(unsafe.Sizeof(file))
	if err = verifyVDDTrust(1, unsafe.Pointer(&file), cacheOnly); err != nil {
		return fmt.Errorf("MttVDD.cat: %w", err)
	}

	// A staged package has no entry in the system catalog database. Pass the
	// exact local catalog to the OS for both members, including before install.
	acquire := vddTrustDLL.NewProc("CryptCATAdminAcquireContext2")
	release := vddTrustDLL.NewProc("CryptCATAdminReleaseContext")
	calc := vddTrustDLL.NewProc("CryptCATAdminCalcHashFromFileHandle2")
	for _, proc := range []*syscall.LazyProc{acquire, release, calc} {
		if err := proc.Find(); err != nil {
			return err
		}
	}
	var admin uintptr
	algorithm, _ := syscall.UTF16PtrFromString("SHA256")
	ok, _, callErr := acquire.Call(uintptr(unsafe.Pointer(&admin)), 0, uintptr(unsafe.Pointer(algorithm)), 0, 0)
	if ok == 0 || admin == 0 {
		return fmt.Errorf("CryptCATAdminAcquireContext2: %w", callErr)
	}
	defer release.Call(admin, 0)
	for _, member := range []struct {
		f   *os.File
		tag string
	}{{inf, strings.ToUpper(vddInfSHA)}, {dll, vddDLLTag}} {
		var hash [32]byte
		size := uint32(len(hash))
		ok, _, callErr = calc.Call(admin, member.f.Fd(), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&hash[0])), 0)
		if ok == 0 {
			return fmt.Errorf("CryptCATAdminCalcHashFromFileHandle2: %w", callErr)
		}
		if size != 32 || fmt.Sprintf("%X", hash) != member.tag {
			return fmt.Errorf("неверный хеш каталога для %s", filepath.Base(member.f.Name()))
		}
		if _, err = member.f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		name, err := syscall.UTF16PtrFromString(member.f.Name())
		if err != nil {
			return err
		}
		tag, _ := syscall.UTF16PtrFromString(member.tag)
		info := vddTrustMember{catalog: catName, tag: tag, member: name, handle: member.f.Fd(), digest: &hash[0], digestLen: size, admin: admin}
		info.size = uint32(unsafe.Sizeof(info))
		if err = verifyVDDTrust(2, unsafe.Pointer(&info), cacheOnly); err != nil {
			return fmt.Errorf("%s в MttVDD.cat: %w", filepath.Base(member.f.Name()), err)
		}
	}
	return nil
}

// verifyStagedVDD does not rely on an installed driver or modify trust.
// The caller still needs explicit local consent and Windows PnP approval.
func verifyStagedVDD(inf string) (signer string, err error) {
	return verifyPinnedVDD(inf, false)
}

func verifyPinnedVDD(inf string, installed bool) (string, error) {
	if !strings.EqualFold(filepath.Base(inf), "MttVDD.inf") {
		return "", errors.New("ожидается MttVDD.inf")
	}
	manifest, err := openVDDFile(inf, vddInfSHA)
	if err != nil {
		return "", err
	}
	defer manifest.Close()
	dir := filepath.Dir(inf)
	cat, err := openVDDFile(filepath.Join(dir, "MttVDD.cat"), pinnedVDDCatalog)
	if err != nil {
		return "", err
	}
	defer cat.Close()
	dll, err := openVDDFile(filepath.Join(dir, "MttVDD.dll"), vddDLLSHA)
	if err != nil {
		return "", err
	}
	defer dll.Close()
	if err = verifyVDDCatalog(cat, manifest, dll, installed); err != nil {
		return "", err
	}
	if installed {
		reported, signer, err := setupINFSigner(inf, true)
		if err != nil {
			return "", err
		}
		// SetupAPI may refer to a renamed copy in CatRoot. It must match every
		// byte of the verified Driver Store catalog.
		check, err := openVDDFile(reported, pinnedVDDCatalog)
		if err != nil {
			return "", err
		}
		check.Close()
		return signer, nil
	}
	return vddPublisher, nil
}

func setupINFSigner(inf string, verifiedVDD bool) (catalog, signer string, err error) {
	dll := setupAPI()
	if dll == nil {
		return "", "", errors.New("SetupAPI недоступен")
	}
	proc := dll.NewProc("SetupVerifyInfFileW")
	if err := proc.Find(); err != nil {
		return "", "", err
	}
	store, err := syscall.UTF16PtrFromString(inf)
	if err != nil {
		return "", "", err
	}
	var info vddINFSignerInfo
	info.size = uint32(unsafe.Sizeof(info))
	result, _, callErr := proc.Call(uintptr(unsafe.Pointer(store)), 0, uintptr(unsafe.Pointer(&info)))
	code, _ := callErr.(syscall.Errno)
	catalog = syscall.UTF16ToString(info.catalog[:])
	signer = syscall.UTF16ToString(info.signer[:])
	if verifiedVDD {
		if !acceptVDDSigner(result != 0, uint32(code), signer, true) {
			return "", "", fmt.Errorf("Windows не подтвердила подпись INF и издателя VDD (0x%08X)", uint32(code))
		}
	} else if result == 0 {
		// Preserve strict legacy verification for explicitly approved third-party adapters.
		return "", "", fmt.Errorf("Windows не подтвердила подпись INF и каталога: %w", callErr)
	}
	if !filepath.IsAbs(catalog) || signer == "" {
		return "", "", errors.New("Windows не вернула путь к подписанному каталогу и издателя")
	}
	if _, err = localC(catalog); err != nil {
		return "", "", err
	}
	return catalog, signer, nil
}
