//go:build windows

package ca

import (
	"encoding/pem"
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

type systemAppender interface {
	Write(p []byte) (int, error)
}

const (
	certEnhKeyUsagePropID = 9
	certFindExisting      = 0xd << 16 // CERT_FIND_EXISTING
)

var procCertSetProp = windows.NewLazySystemDLL("crypt32.dll").NewProc("CertSetCertificateContextProperty")

// serverAuthEKU é a lista DER com um só uso: autenticação de servidor (1.3.6.1.5.5.7.3.1).
var serverAuthEKU = []byte{0x30, 0x0a, 0x06, 0x08, 0x2b, 0x06, 0x01, 0x05, 0x05, 0x07, 0x03, 0x01}

// openMachineRoot abre o repositório "Autoridades Raiz Confiáveis" da máquina, usado por
// Edge, Chrome, Brave, apps nativos e Firefox (que importa as raízes do Windows).
func openMachineRoot(readOnly bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.CERT_SYSTEM_STORE_LOCAL_MACHINE | windows.CERT_STORE_OPEN_EXISTING_FLAG)
	if readOnly {
		flags |= windows.CERT_STORE_READONLY_FLAG
	}
	return windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM_W, 0, 0, flags, uintptr(unsafe.Pointer(name)))
}

func certContext(rootPEM []byte) (*windows.CertContext, error) {
	block, _ := pem.Decode(rootPEM)
	if block == nil || len(block.Bytes) == 0 {
		return nil, errors.New("rootCA inválida (PEM)")
	}
	return windows.CertCreateCertificateContext(windows.X509_ASN_ENCODING, &block.Bytes[0], uint32(len(block.Bytes)))
}

func findInStore(store windows.Handle, ctx *windows.CertContext) *windows.CertContext {
	found, err := windows.CertFindCertificateInStore(store, windows.X509_ASN_ENCODING, 0, certFindExisting, unsafe.Pointer(ctx), nil)
	if err != nil {
		return nil
	}
	return found
}

// SystemTrustInstalled informa se a rootCA embutida já é confiável na máquina (não exige admin).
func SystemTrustInstalled() bool {
	rootPEM, ok := EmbeddedRootPEM()
	if !ok {
		return false
	}
	ctx, err := certContext(rootPEM)
	if err != nil {
		return false
	}
	defer windows.CertFreeCertificateContext(ctx)
	store, err := openMachineRoot(true)
	if err != nil {
		return false
	}
	defer windows.CertCloseStore(store, 0)
	found := findInStore(store, ctx)
	if found == nil {
		return false
	}
	_ = windows.CertFreeCertificateContext(found)
	return true
}

// InstallSystemTrust adiciona a rootCA ao repositório da máquina (exige Administrador).
// A raiz entra habilitada só para HTTPS: não vale para assinar programas nem e-mail.
func InstallSystemTrust(buf systemAppender, rootPEM []byte) error {
	ctx, err := certContext(rootPEM)
	if err != nil {
		return err
	}
	defer windows.CertFreeCertificateContext(ctx)

	blob := windows.DataBlob{Size: uint32(len(serverAuthEKU)), Data: &serverAuthEKU[0]}
	if r, _, e := procCertSetProp.Call(uintptr(unsafe.Pointer(ctx)), certEnhKeyUsagePropID, 0, uintptr(unsafe.Pointer(&blob))); r == 0 {
		return fmt.Errorf("limitar a rootCA a HTTPS: %w", e)
	}

	store, err := openMachineRoot(false)
	if err != nil {
		return fmt.Errorf("abrir repositório de raízes (precisa de Administrador): %w", err)
	}
	defer windows.CertCloseStore(store, 0)
	if err := windows.CertAddCertificateContextToStore(store, ctx, windows.CERT_STORE_ADD_REPLACE_EXISTING, nil); err != nil {
		return fmt.Errorf("gravar rootCA: %w", err)
	}
	if buf != nil {
		fmt.Fprintf(buf, "[ca] rootCA instalada no repositório de raízes do Windows (só HTTPS)\n")
	}
	return nil
}

// UninstallSystemTrust remove a rootCA do repositório da máquina.
func UninstallSystemTrust(buf systemAppender) error {
	rootPEM, ok := EmbeddedRootPEM()
	if !ok {
		return nil
	}
	ctx, err := certContext(rootPEM)
	if err != nil {
		return err
	}
	defer windows.CertFreeCertificateContext(ctx)
	store, err := openMachineRoot(false)
	if err != nil {
		return fmt.Errorf("abrir repositório de raízes (precisa de Administrador): %w", err)
	}
	defer windows.CertCloseStore(store, 0)
	found := findInStore(store, ctx)
	if found == nil {
		return nil
	}
	// CertDeleteCertificateFromStore libera o contexto, com ou sem erro.
	if err := windows.CertDeleteCertificateFromStore(found); err != nil {
		return fmt.Errorf("remover rootCA: %w", err)
	}
	if buf != nil {
		fmt.Fprintf(buf, "[ca] rootCA removida do repositório de raízes do Windows\n")
	}
	return nil
}

func EnsureRootFile(destPath string, rootPEM []byte) error {
	return WriteRootFile(destPath, rootPEM)
}
