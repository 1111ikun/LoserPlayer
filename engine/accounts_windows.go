package main

/*
#cgo LDFLAGS: -lcrypt32 -lcomdlg32 -luser32 -lshell32 -lole32
#include <windows.h>
#include <wincrypt.h>
#include <commdlg.h>
#include <shlobj.h>
// Called only by the explicit "paste public episode link" menu action.
static void pasteEpisodeURL(WCHAR *dest, size_t capacity){
 if(!OpenClipboard(NULL))return;
 HANDLE data=GetClipboardData(CF_UNICODETEXT);
 if(data){
  size_t length=GlobalSize(data)/sizeof(WCHAR);
  const WCHAR *src=GlobalLock(data);
  if(src){
   size_t n=0;
   while(n<capacity && n<length && src[n])n++;
   if(n<capacity && n<length)memcpy(dest,src,n*sizeof(WCHAR));
   GlobalUnlock(data);
  }
 }
 CloseClipboard();
}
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
static int pickFile(int mode,WCHAR *buf,DWORD len){
 int save=mode==1;
 OPENFILENAMEW dlg={0};
 dlg.lStructSize=sizeof(dlg);
 HWND hwnd=GetForegroundWindow();
 DWORD pid=0;
 GetWindowThreadProcessId(hwnd,&pid);
 if(pid==GetCurrentProcessId())dlg.hwndOwner=hwnd;
 dlg.lpstrFilter=mode==2 ? L"Danmaku (*.xml, *.json)\0*.xml;*.json\0\0" : L"Loser Player (*.lpvault)\0*.lpvault\0\0";
 if(mode!=2)dlg.lpstrDefExt=L"lpvault";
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
	if save {
		return pickFile(1)
	}
	return pickFile(0)
}

func pasteEpisodeLink() string {
	buf := make([]uint16, 4096)
	C.pasteEpisodeURL((*C.WCHAR)(&buf[0]), C.size_t(len(buf)))
	return publicEpisodeLink(syscall.UTF16ToString(buf))
}

func selectDanmuFile(string) (string, error) { return pickFile(2) }

func pickFile(mode C.int) (string, error) {
	buf := make([]uint16, 32768)
	switch C.pickFile(mode, (*C.WCHAR)(&buf[0]), C.DWORD(len(buf))) {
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
