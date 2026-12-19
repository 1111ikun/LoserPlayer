package main

/*
#cgo LDFLAGS: -lcrypt32 -lcomdlg32 -luser32 -lshell32 -lole32
#include <windows.h>
#include <wincrypt.h>
#include <commdlg.h>
#include <shlobj.h>
static int pickCacheFolder(WCHAR *buf){
 HRESULT hr=CoInitializeEx(NULL,COINIT_APARTMENTTHREADED);
 if(FAILED(hr))return -1;
 BROWSEINFOW dlg={0};
 dlg.lpszTitle=L"Loser Player";
 dlg.ulFlags=BIF_RETURNONLYFSDIRS|BIF_NEWDIALOGSTYLE;
 HWND hwnd=GetForegroundWindow();
 DWORD pid=0;
 GetWindowThreadProcessId(hwnd,&pid);
 if(pid==GetCurrentProcessId())dlg.hwndOwner=hwnd;
 PIDLIST_ABSOLUTE id=SHBrowseForFolderW(&dlg);
 int result=0;
 if(id){
  result=SHGetPathFromIDListW(id,buf)?1:-1;
  CoTaskMemFree(id);
 }
 CoUninitialize();
 return result;
}
static int protect(BYTE *src,DWORD n,int enc, DATA_BLOB *out){
 DATA_BLOB in={n,src};
 if(enc) return CryptProtectData(&in,L"Loser Player",NULL,NULL,NULL,CRYPTPROTECT_UI_FORBIDDEN,out);
 return CryptUnprotectData(&in,NULL,NULL,NULL,NULL,CRYPTPROTECT_UI_FORBIDDEN,out);
}
static void releaseData(DATA_BLOB *b){ SecureZeroMemory(b->pbData,b->cbData);LocalFree(b->pbData); }
static int pickBackup(int save,WCHAR *buf,DWORD len){
 OPENFILENAMEW dlg={0};
 dlg.lStructSize=sizeof(dlg);
 HWND hwnd=GetForegroundWindow();
 DWORD pid=0;
 GetWindowThreadProcessId(hwnd,&pid);
 if(pid==GetCurrentProcessId())dlg.hwndOwner=hwnd;
 dlg.lpstrFilter=L"Loser Player (*.lpvault)\0*.lpvault\0\0";
 dlg.lpstrDefExt=L"lpvault";
 dlg.lpstrFile=buf;
 dlg.nMaxFile=len;
 dlg.Flags=OFN_EXPLORER|OFN_NOCHANGEDIR|OFN_PATHMUSTEXIST|OFN_HIDEREADONLY|(save?OFN_OVERWRITEPROMPT:OFN_FILEMUSTEXIST);
 if(save)lstrcpyW(buf,L"LoserPlayer.lpvault");
 if(save?GetSaveFileNameW(&dlg):GetOpenFileNameW(&dlg))return 1;
 return CommDlgExtendedError()?-1:0;
}
*/
import "C"
import (
	"errors"
	"syscall"
	"unsafe"
)

func localCrypt(raw []byte, save bool) ([]byte, error) {
	var out C.DATA_BLOB
	var f C.int
	if save {
		f = 1
	}
	if len(raw) == 0 || C.protect((*C.BYTE)(&raw[0]), C.DWORD(len(raw)), f, &out) == 0 {
		return nil, errors.New("当前 Windows 用户无法加解密账号，未写入磁盘")
	}
	defer C.releaseData(&out)
	return C.GoBytes(unsafe.Pointer(out.pbData), C.int(out.cbData)), nil
}
func backupDialog(save bool) (string, error) {
	buf := make([]uint16, 32768)
	var f C.int
	if save {
		f = 1
	}
	switch C.pickBackup(f, (*C.WCHAR)(&buf[0]), C.DWORD(len(buf))) {
	case 0:
		return "", nil
	case 1:
		return syscall.UTF16ToString(buf), nil
	}
	return "", errors.New("无法打开系统文件选择器")
}

func folderDialog() (string, error) {
	buf := make([]uint16, 32768)
	switch C.pickCacheFolder((*C.WCHAR)(&buf[0])) {
	case 0:
		return "", nil
	case 1:
		return syscall.UTF16ToString(buf), nil
	}
	return "", errors.New("无法打开目录选择器，请直接填写路径")
}
