package dev.loser.player

import android.content.Context
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.GoogleApiAvailability
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.*
import com.google.zxing.*
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

internal fun systemScan(ctx:Context,done:(String?)->Unit,fallback:()->Unit){
    if(GoogleApiAvailability.getInstance().isGooglePlayServicesAvailable(ctx)!=ConnectionResult.SUCCESS){
        fallback()
        return
    }
    runCatching{
        val options=GmsBarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).enableAutoZoom().build()
        GmsBarcodeScanning.getClient(ctx,options).startScan()
            .addOnSuccessListener{if(it.rawValue!=null)done(it.rawValue) else fallback()}
            .addOnCanceledListener{done(null)}
            .addOnFailureListener{fallback()}
    }.onFailure{fallback()}
}

@Composable internal fun QRScan(onRead:(String)->Unit,failed:()->Unit){
    val ctx=LocalContext.current
    val owner=LocalLifecycleOwner.current
    val view=remember(ctx){PreviewView(ctx).apply{
        implementationMode=PreviewView.ImplementationMode.COMPATIBLE
        scaleType=PreviewView.ScaleType.FILL_CENTER
    }}
    AndroidView(factory={view},modifier=Modifier.widthIn(max=360.dp).fillMaxWidth().aspectRatio(1f).clip(Shape))
    DisposableEffect(view,owner){
        val live=AtomicBoolean(true)
        val main=ContextCompat.getMainExecutor(ctx)
        val worker=Executors.newSingleThreadExecutor()
        val reader=QRCodeReader()
        val preview=Preview.Builder().build().also{it.setSurfaceProvider(view.surfaceProvider)}
        val analysis=ImageAnalysis.Builder().setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST).build()
        analysis.setAnalyzer(worker){frame->
            try{
                if(!live.get())return@setAnalyzer
                val y=frame.planes[0]
                val bytes=ByteArray(y.buffer.remaining())
                y.buffer.get(bytes)
                val src=PlanarYUVLuminanceSource(bytes,y.rowStride,frame.height,0,0,frame.width,frame.height,false)
                val text=reader.decode(BinaryBitmap(HybridBinarizer(src))).text
                main.execute{if(live.compareAndSet(true,false))onRead(text)}
            }catch(_:ReaderException){
                // Most frames do not have a complete code.
            }finally{frame.close()}
        }
        var provider:ProcessCameraProvider?=null
        runCatching{
            val future=ProcessCameraProvider.getInstance(ctx)
            future.addListener({
                if(live.get())runCatching{
                    val camera=future.get()
                    provider=camera
                    val lens=if(camera.hasCamera(CameraSelector.DEFAULT_BACK_CAMERA))CameraSelector.DEFAULT_BACK_CAMERA else CameraSelector.DEFAULT_FRONT_CAMERA
                    camera.bindToLifecycle(owner,lens,preview,analysis)
                }.onFailure{if(live.compareAndSet(true,false))failed()}
            },main)
        }.onFailure{if(live.compareAndSet(true,false))failed()}
        onDispose{
            live.set(false)
            analysis.clearAnalyzer()
            provider?.unbind(preview,analysis)
            worker.shutdown()
        }
    }
}
