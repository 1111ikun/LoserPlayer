@file:Suppress("DEPRECATION")
package dev.loser.player

import android.content.Context
import android.net.*
import android.net.nsd.*
import android.net.wifi.WifiManager
import android.os.Handler
import android.os.Looper
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalContext
import java.net.Inet4Address

private const val REMOTE_SERVICE="_loserplayer._tcp."
private const val SAVED_SERVICE="_lpremote._tcp."
internal data class NearbyTV(val name:String,val address:String,val pin:String)
internal fun localAddress(ctx:Context,peer:String?=null):String?=runCatching{
    val cm=ctx.getSystemService(ConnectivityManager::class.java)
    val target=peer?.substringBefore(':')?.let{host->
        if(!host.matches(Regex("""(?:\d{1,3}\.){3}\d{1,3}""")))return null
        val bytes=host.split('.').map{it.toInt().also{n->if(n>255)return null}.toByte()}.toByteArray()
        java.net.InetAddress.getByAddress(bytes)
    }
    cm.allNetworks.sortedByDescending{it==cm.activeNetwork}.firstNotNullOfOrNull{network->
        val caps=cm.getNetworkCapabilities(network)?:return@firstNotNullOfOrNull null
        if(!caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) &&
            !caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))return@firstNotNullOfOrNull null
        cm.getLinkProperties(network)?.linkAddresses?.firstOrNull{
            it.address is Inet4Address && it.address.isSiteLocalAddress &&
                (target==null || sameSubnet(it,target))
        }?.address?.hostAddress
    }
}.getOrNull()

private fun sameSubnet(local:LinkAddress,target:java.net.InetAddress):Boolean{
    if(target !is Inet4Address || !target.isSiteLocalAddress || local.prefixLength !in 1..32)return false
    val bits=32-local.prefixLength
    fun address(a:java.net.InetAddress)=java.nio.ByteBuffer.wrap(a.address).int ushr bits
    return address(local.address)==address(target)
}

internal fun Context.multicast()=runCatching{
    applicationContext.getSystemService(WifiManager::class.java).createMulticastLock("LoserPlayer.remote").apply{acquire()}
}.getOrNull()

@Composable internal fun AnnounceTV(address:String,pin:String,trusted:Boolean=false,failed:()->Unit){
    val ctx=LocalContext.current
    DisposableEffect(address,pin,trusted){
        val manager=ctx.getSystemService(NsdManager::class.java)
        val lock=ctx.multicast()
        val ui=Handler(Looper.getMainLooper())
        var open=true
        val listener=object:NsdManager.RegistrationListener{
            override fun onServiceRegistered(info:NsdServiceInfo){}
            override fun onServiceUnregistered(info:NsdServiceInfo){}
            override fun onRegistrationFailed(info:NsdServiceInfo,code:Int){ui.post{if(open)failed()}}
            override fun onUnregistrationFailed(info:NsdServiceInfo,code:Int){}
        }
        val registered=runCatching{
            val info=NsdServiceInfo().apply{
                serviceName="Loser TV · "+android.os.Build.MODEL.take(22)
                serviceType=if(trusted)SAVED_SERVICE else REMOTE_SERVICE
                port=address.substringAfter(':').toInt()
                setAttribute("fp",pin)
            }
            manager.registerService(info,NsdManager.PROTOCOL_DNS_SD,listener)
        }.isSuccess
        if(!registered)failed()
        onDispose{
            open=false
            if(registered)runCatching{manager.unregisterService(listener)}
            lock?.release()
        }
    }
}

@Composable internal fun NearbyDevices(refresh:Int,onChange:(List<NearbyTV>)->Unit,trusted:Boolean=false,failed:()->Unit){
    val ctx=LocalContext.current
    DisposableEffect(refresh,ctx,trusted){
        val manager=ctx.getSystemService(NsdManager::class.java)
        val lock=ctx.multicast()
        val ui=Handler(Looper.getMainLooper())
        var open=true
        val nearby=mutableMapOf<String,NearbyTV>()
        val queue=ArrayDeque<NsdServiceInfo>()
        val found=mutableSetOf<String>()
        var resolving=false
        // Older Android NSD implementations allow only one resolve at a time.
        fun resolve(){
            if(!open||resolving||queue.isEmpty())return
            val service=queue.removeFirst()
            resolving=true
            fun finish(info:NsdServiceInfo?){
                ui.post{
                    if(!open)return@post
                    val name=service.serviceName
                    val ip=if(info!=null && android.os.Build.VERSION.SDK_INT>=34)
                        info.hostAddresses.filterIsInstance<Inet4Address>().firstOrNull{it.isSiteLocalAddress}
                    else info?.host as? Inet4Address
                    val pin=info?.attributes?.get("fp")?.decodeToString().orEmpty()
                    if(name in found && info!=null && ip?.isSiteLocalAddress==true && info.port in 1024..65535 &&
                        pin.matches(Regex("[A-Za-z0-9_-]{43}"))){
                        val addr=ip.hostAddress.orEmpty()+":"+info.port
                        if(localAddress(ctx,addr)!=null){
                            nearby[name]=NearbyTV(name,addr,pin)
                            onChange(nearby.values.toList())
                        }
                    }
                    resolving=false
                    resolve()
                }
            }
            runCatching{manager.resolveService(service,object:NsdManager.ResolveListener{
                override fun onServiceResolved(info:NsdServiceInfo)=finish(info)
                override fun onResolveFailed(info:NsdServiceInfo,code:Int)=finish(null)
            })}.onFailure{finish(null)}
        }
        val listener=object:NsdManager.DiscoveryListener{
            override fun onDiscoveryStarted(type:String){}
            override fun onDiscoveryStopped(type:String){}
            override fun onStartDiscoveryFailed(type:String,code:Int){ui.post{if(open)failed()}}
            override fun onStopDiscoveryFailed(type:String,code:Int){}
            override fun onServiceFound(info:NsdServiceInfo){
                ui.post{
                    if(open && found.size<32 && found.add(info.serviceName)){
                        queue.addLast(info);resolve()
                    }
                }
            }
            override fun onServiceLost(info:NsdServiceInfo){
                ui.post{
                    if(open){
                        found.remove(info.serviceName)
                        nearby.remove(info.serviceName)
                        queue.removeAll{it.serviceName==info.serviceName}
                        onChange(nearby.values.toList())
                    }
                }
            }
        }
        val started=runCatching{manager.discoverServices(if(trusted)SAVED_SERVICE else REMOTE_SERVICE,NsdManager.PROTOCOL_DNS_SD,listener)}.isSuccess
        if(!started)failed()
        onDispose{
            open=false
            if(started)runCatching{manager.stopServiceDiscovery(listener)}
            lock?.release()
        }
    }
}
